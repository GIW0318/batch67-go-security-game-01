package task

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"math/big"
	"sort"
	"sync"
)

// Errors reported while resolving one-way contacts, drop windows and pushes.
var (
	ErrInvalidRequest   = errors.New("invalid fence request")
	ErrFrameRegression  = errors.New("frame regression")
	ErrPlatformExists   = errors.New("platform already registered")
	ErrPlatformNotFound = errors.New("platform not found")
	ErrEntityExists     = errors.New("entity already registered")
	ErrEntityNotFound   = errors.New("entity not found")
	ErrPlatformLimit    = errors.New("platform count limit reached")
	ErrDropBusy         = errors.New("drop window already open")
	ErrDropBudget       = errors.New("drop crosses more platforms than the frame budget")
	ErrBadSnapshot      = errors.New("bad fence snapshot")
)

// FenceConfig carries the window, budget and push bounds of one fence.
type FenceConfig struct {
	DropWindowFrames int
	MaxDropPerFrame  int
	MaxPushOut       int
	MaxPlatforms     int
}

// PlatformSpec registers one one-way platform slab.
type PlatformSpec struct {
	ID        string
	X         int
	Width     int
	TopY      int
	Thickness int
}

// PlatformState is one registered slab as seen by callers.
type PlatformState struct {
	ID        string
	X         int
	Width     int
	TopY      int
	Thickness int
}

// EntityState is one tracked body as seen by callers.
type EntityState struct {
	ID            string
	X             int
	Width         int
	FeetY         int
	Grounded      bool
	PlatformID    string
	DropRemaining int
	PushDir       int
}

// Contact reports how one MoveEntity call was resolved.
type Contact struct {
	EntityID    string
	Frame       int
	Landed      bool
	PlatformID  string
	Grounded    bool
	DropStarted bool
	Dropped     bool
	X           int
	FeetY       int
}

// FenceStats reports cumulative counters.
type FenceStats struct {
	Landings      int
	Drops         int
	PassThroughs  int
	Pushes        int
	PushClamps    int
	BudgetRejects int
}

type fencePlatform struct {
	id        string
	x         int
	width     int
	topY      int
	thickness int
}

type fenceEntity struct {
	id           string
	x            int
	width        int
	feetY        int
	grounded     bool
	platform     string
	dropDeadline int
	pushDir      int
}

// OneWayPlatformFence owns the one-way slab table, drop-through windows and
// side push resolution of one world. All exported operations are synchronized.
type OneWayPlatformFence struct {
	mu        sync.RWMutex
	cfg       FenceConfig
	frame     int
	platforms map[string]*fencePlatform
	entities  map[string]*fenceEntity
	stats     FenceStats
}

// NewOneWayPlatformFence builds an empty world at frame zero.
func NewOneWayPlatformFence(cfg FenceConfig) *OneWayPlatformFence {
	return &OneWayPlatformFence{
		cfg:       cfg,
		platforms: make(map[string]*fencePlatform),
		entities:  make(map[string]*fenceEntity),
	}
}

// Config returns the bounds the fence was built with.
func (f *OneWayPlatformFence) Config() FenceConfig {
	f.mu.RLock()
	defer f.mu.RUnlock()
	return f.cfg
}

// Frame returns the current logical frame.
func (f *OneWayPlatformFence) Frame() int {
	f.mu.RLock()
	defer f.mu.RUnlock()
	return f.frame
}

// AdvanceTo moves the logical frame forward and closes expired drop windows.
func (f *OneWayPlatformFence) AdvanceTo(frame int) error {
	if frame < 0 {
		return ErrFrameRegression
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if frame < f.frame {
		return ErrFrameRegression
	}
	f.frame = frame
	f.expireDropsLocked()
	return nil
}

// AddPlatform registers one one-way slab.
func (f *OneWayPlatformFence) AddPlatform(spec PlatformSpec) error {
	if spec.ID == "" || spec.Width <= 0 || spec.Thickness <= 0 ||
		!spanFits(spec.X, spec.Width) || !spanFits(spec.TopY, spec.Thickness) {
		return ErrInvalidRequest
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.platforms[spec.ID]; ok {
		return ErrPlatformExists
	}
	if f.cfg.MaxPlatforms > 0 && len(f.platforms) >= f.cfg.MaxPlatforms {
		return ErrPlatformLimit
	}
	f.platforms[spec.ID] = &fencePlatform{
		id:        spec.ID,
		x:         spec.X,
		width:     spec.Width,
		topY:      spec.TopY,
		thickness: spec.Thickness,
	}
	return nil
}

// MovePlatform repositions a slab and updates standing contacts against its
// current top.
func (f *OneWayPlatformFence) MovePlatform(id string, x, topY int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	p, ok := f.platforms[id]
	if !ok {
		return ErrPlatformNotFound
	}
	if !spanFits(x, p.width) || !spanFits(topY, p.thickness) {
		return ErrInvalidRequest
	}
	p.x = x
	p.topY = topY
	for _, entityID := range sortedEntityIDs(f.entities) {
		e := f.entities[entityID]
		if !e.grounded || e.platform != id {
			continue
		}
		if spansOverlap(e.x, e.width, p.x, p.width) {
			e.feetY = p.topY
			continue
		}
		e.grounded = false
		e.platform = ""
	}
	return nil
}

// AddEntity registers one tracked body.
func (f *OneWayPlatformFence) AddEntity(id string, x, width, feetY int) error {
	if id == "" || width <= 0 || !spanFits(x, width) {
		return ErrInvalidRequest
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.entities[id]; ok {
		return ErrEntityExists
	}
	f.entities[id] = &fenceEntity{id: id, x: x, width: width, feetY: feetY}
	return nil
}

// MoveEntity advances one body and resolves its one-way contacts.
func (f *OneWayPlatformFence) MoveEntity(id string, dx, dy int, down bool) (Contact, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	e, ok := f.entities[id]
	if !ok {
		return Contact{}, ErrEntityNotFound
	}
	oldFeet := e.feetY
	newX, ok := addInt(e.x, dx)
	if !ok || !spanFits(newX, e.width) {
		return Contact{}, ErrInvalidRequest
	}
	newFeet, ok := addInt(e.feetY, dy)
	if !ok {
		return Contact{}, ErrInvalidRequest
	}

	activeDrop := e.dropDeadline > 0 && f.frame < e.dropDeadline
	if down && activeDrop {
		return Contact{}, ErrDropBusy
	}

	contact := Contact{
		EntityID: id,
		Frame:    f.frame,
		X:        e.x,
		FeetY:    e.feetY,
		Grounded: e.grounded,
	}
	if e.grounded {
		contact.PlatformID = e.platform
	}

	// A grounded body can remove its collision layer atomically. Vertical
	// motion is consumed by the standing contact on the request frame.
	if down && e.grounded && !activeDrop {
		p, exists := f.platforms[e.platform]
		if exists && spansOverlap(e.x, e.width, p.x, p.width) {
			if f.cfg.DropWindowFrames <= 0 {
				return Contact{}, ErrInvalidRequest
			}
			deadline, ok := addInt(f.frame, f.cfg.DropWindowFrames)
			if !ok || deadline <= f.frame {
				return Contact{}, ErrInvalidRequest
			}
			e.x = newX
			e.feetY = p.topY
			e.grounded = false
			e.platform = ""
			e.dropDeadline = deadline
			e.pushDir = 0
			f.stats.Drops++
			contact.DropStarted = true
			contact.X = e.x
			contact.FeetY = e.feetY
			contact.Grounded = false
			contact.PlatformID = ""
			return contact, nil
		}
		// The cached contact no longer matches the slab. Fall through to the
		// normal airborne resolution instead of trusting stale state.
		e.grounded = false
		e.platform = ""
	}

	if activeDrop {
		crossed := f.crossedPlatforms(e.x, newX, e.feetY, newFeet, e.width)
		maxCrossed := f.cfg.MaxDropPerFrame
		if maxCrossed < 0 {
			maxCrossed = 0
		}
		if len(crossed) > maxCrossed {
			f.stats.BudgetRejects++
			return Contact{}, ErrDropBudget
		}
		e.x = newX
		e.feetY = newFeet
		f.stats.PassThroughs += len(crossed)
		contact.X = e.x
		contact.FeetY = e.feetY
		contact.Grounded = false
		contact.PlatformID = ""
		contact.Dropped = len(crossed) > 0
		return contact, nil
	}

	// Re-check a standing contact against the slab's current top rather than
	// the top cached at the previous landing.
	if e.grounded {
		p, exists := f.platforms[e.platform]
		if !exists || !spansOverlap(newX, e.width, p.x, p.width) {
			e.grounded = false
			e.platform = ""
		} else if dy < 0 {
			// An upward move leaves the surface.
			e.feetY = newFeet
			e.grounded = false
			e.platform = ""
		} else {
			e.x = newX
			e.feetY = p.topY
			contact.X = e.x
			contact.FeetY = e.feetY
			contact.Grounded = true
			contact.PlatformID = p.id
			return contact, nil
		}
	}

	e.x = newX
	e.feetY = newFeet
	if dy > 0 {
		if p := f.highestCrossedPlatform(newX, e.width, oldFeet, newFeet); p != nil {
			e.feetY = p.topY
			e.grounded = true
			e.platform = p.id
			f.stats.Landings++
			contact.Landed = true
			contact.PlatformID = p.id
			contact.Grounded = true
		}
	}
	contact.X = e.x
	contact.FeetY = e.feetY
	contact.PlatformID = e.platform
	contact.Grounded = e.grounded
	return contact, nil
}

// Entity returns one tracked body.
func (f *OneWayPlatformFence) Entity(id string) (EntityState, error) {
	f.mu.RLock()
	defer f.mu.RUnlock()
	e, ok := f.entities[id]
	if !ok {
		return EntityState{}, ErrEntityNotFound
	}
	remaining := 0
	if e.dropDeadline > 0 && e.dropDeadline > f.frame {
		remaining = e.dropDeadline - f.frame
	}
	return EntityState{
		ID:            e.id,
		X:             e.x,
		Width:         e.width,
		FeetY:         e.feetY,
		Grounded:      e.grounded,
		PlatformID:    e.platform,
		DropRemaining: remaining,
		PushDir:       e.pushDir,
	}, nil
}

// Platform returns one registered slab.
func (f *OneWayPlatformFence) Platform(id string) (PlatformState, error) {
	f.mu.RLock()
	defer f.mu.RUnlock()
	p, ok := f.platforms[id]
	if !ok {
		return PlatformState{}, ErrPlatformNotFound
	}
	return PlatformState{ID: p.id, X: p.x, Width: p.width, TopY: p.topY, Thickness: p.thickness}, nil
}

// DropRemaining returns the frames left in the drop window of one body.
func (f *OneWayPlatformFence) DropRemaining(id string) (int, error) {
	f.mu.RLock()
	defer f.mu.RUnlock()
	e, ok := f.entities[id]
	if !ok {
		return 0, ErrEntityNotFound
	}
	if e.dropDeadline <= 0 || e.dropDeadline <= f.frame {
		return 0, nil
	}
	return e.dropDeadline - f.frame, nil
}

// Stats reports cumulative counters.
func (f *OneWayPlatformFence) Stats() FenceStats {
	f.mu.RLock()
	defer f.mu.RUnlock()
	return f.stats
}

const (
	snapshotMagic   = "gsb-oneway-platform-fence"
	snapshotVersion = 1
)

type platformSnapshot struct {
	ID        string `json:"id"`
	X         int    `json:"x"`
	Width     int    `json:"width"`
	TopY      int    `json:"top_y"`
	Thickness int    `json:"thickness"`
}

type entitySnapshot struct {
	ID            string `json:"id"`
	X             int    `json:"x"`
	Width         int    `json:"width"`
	FeetY         int    `json:"feet_y"`
	Grounded      bool   `json:"grounded"`
	PlatformID    string `json:"platform_id"`
	DropRemaining int    `json:"drop_remaining"`
	PushDir       int    `json:"push_dir"`
}

type snapshotPayload struct {
	Magic     string             `json:"magic"`
	Version   int                `json:"version"`
	Config    FenceConfig        `json:"config"`
	Frame     int                `json:"frame"`
	Platforms []platformSnapshot `json:"platforms"`
	Entities  []entitySnapshot   `json:"entities"`
	Stats     FenceStats         `json:"stats"`
}

type snapshotEnvelope struct {
	snapshotPayload
	Checksum string `json:"checksum"`
}

// Snapshot exports the full fence state.
func (f *OneWayPlatformFence) Snapshot() ([]byte, error) {
	f.mu.RLock()
	payload := snapshotPayload{
		Magic:   snapshotMagic,
		Version: snapshotVersion,
		Config:  f.cfg,
		Frame:   f.frame,
		Stats:   f.stats,
	}
	payload.Platforms = make([]platformSnapshot, 0, len(f.platforms))
	for _, id := range sortedPlatformIDs(f.platforms) {
		p := f.platforms[id]
		payload.Platforms = append(payload.Platforms, platformSnapshot{
			ID: p.id, X: p.x, Width: p.width, TopY: p.topY, Thickness: p.thickness,
		})
	}
	payload.Entities = make([]entitySnapshot, 0, len(f.entities))
	for _, id := range sortedEntityIDs(f.entities) {
		e := f.entities[id]
		remaining := 0
		if e.dropDeadline > 0 && e.dropDeadline > f.frame {
			remaining = e.dropDeadline - f.frame
		}
		payload.Entities = append(payload.Entities, entitySnapshot{
			ID:            e.id,
			X:             e.x,
			Width:         e.width,
			FeetY:         e.feetY,
			Grounded:      e.grounded,
			PlatformID:    e.platform,
			DropRemaining: remaining,
			PushDir:       e.pushDir,
		})
	}
	f.mu.RUnlock()

	body, err := json.Marshal(payload)
	if err != nil {
		return nil, ErrBadSnapshot
	}
	sum := sha256.Sum256(body)
	return json.Marshal(snapshotEnvelope{
		snapshotPayload: payload,
		Checksum:        hex.EncodeToString(sum[:]),
	})
}

// Restore replaces the full fence state from a snapshot. The receiver is left
// untouched when the snapshot is malformed or internally inconsistent.
func (f *OneWayPlatformFence) Restore(data []byte) error {
	if len(data) == 0 {
		return ErrBadSnapshot
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	var envelope snapshotEnvelope
	if err := decoder.Decode(&envelope); err != nil {
		return ErrBadSnapshot
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return ErrBadSnapshot
	}
	p := envelope.snapshotPayload
	if p.Magic != snapshotMagic || p.Version != snapshotVersion || p.Frame < 0 {
		return ErrBadSnapshot
	}
	body, err := json.Marshal(p)
	if err != nil {
		return ErrBadSnapshot
	}
	want := sha256.Sum256(body)
	got, err := hex.DecodeString(envelope.Checksum)
	if err != nil || !bytes.Equal(got, want[:]) {
		return ErrBadSnapshot
	}

	platforms, err := restorePlatforms(p.Config, p.Platforms)
	if err != nil {
		return ErrBadSnapshot
	}
	entities, err := restoreEntities(p.Frame, p.Config, platforms, p.Entities)
	if err != nil {
		return ErrBadSnapshot
	}
	if err := validateStats(p.Stats); err != nil {
		return ErrBadSnapshot
	}

	f.mu.Lock()
	defer f.mu.Unlock()
	f.cfg = p.Config
	f.frame = p.Frame
	f.platforms = platforms
	f.entities = entities
	f.stats = p.Stats
	return nil
}

func restorePlatforms(cfg FenceConfig, snapshots []platformSnapshot) (map[string]*fencePlatform, error) {
	platforms := make(map[string]*fencePlatform, len(snapshots))
	for _, snapshot := range snapshots {
		if snapshot.ID == "" || snapshot.Width <= 0 || snapshot.Thickness <= 0 ||
			!spanFits(snapshot.X, snapshot.Width) || !spanFits(snapshot.TopY, snapshot.Thickness) {
			return nil, ErrBadSnapshot
		}
		if _, ok := platforms[snapshot.ID]; ok {
			return nil, ErrBadSnapshot
		}
		platforms[snapshot.ID] = &fencePlatform{
			id:        snapshot.ID,
			x:         snapshot.X,
			width:     snapshot.Width,
			topY:      snapshot.TopY,
			thickness: snapshot.Thickness,
		}
	}
	if cfg.MaxPlatforms > 0 && len(platforms) > cfg.MaxPlatforms {
		return nil, ErrBadSnapshot
	}
	return platforms, nil
}

func restoreEntities(frame int, cfg FenceConfig, platforms map[string]*fencePlatform, snapshots []entitySnapshot) (map[string]*fenceEntity, error) {
	entities := make(map[string]*fenceEntity, len(snapshots))
	for _, snapshot := range snapshots {
		if snapshot.ID == "" || snapshot.Width <= 0 || !spanFits(snapshot.X, snapshot.Width) ||
			snapshot.DropRemaining < 0 {
			return nil, ErrBadSnapshot
		}
		if _, ok := entities[snapshot.ID]; ok {
			return nil, ErrBadSnapshot
		}
		if snapshot.PushDir < -1 || snapshot.PushDir > 1 {
			return nil, ErrBadSnapshot
		}
		if snapshot.DropRemaining > 0 && (snapshot.Grounded || snapshot.PlatformID != "") {
			return nil, ErrBadSnapshot
		}
		if snapshot.DropRemaining == 0 && snapshot.PlatformID != "" && !snapshot.Grounded {
			return nil, ErrBadSnapshot
		}
		if snapshot.Grounded {
			p, ok := platforms[snapshot.PlatformID]
			if !ok || !spansOverlap(snapshot.X, snapshot.Width, p.x, p.width) || snapshot.FeetY != p.topY {
				return nil, ErrBadSnapshot
			}
		}
		e := &fenceEntity{
			id:       snapshot.ID,
			x:        snapshot.X,
			width:    snapshot.Width,
			feetY:    snapshot.FeetY,
			grounded: snapshot.Grounded,
			platform: snapshot.PlatformID,
			pushDir:  snapshot.PushDir,
		}
		if snapshot.DropRemaining > 0 {
			if cfg.DropWindowFrames <= 0 || snapshot.DropRemaining > cfg.DropWindowFrames {
				return nil, ErrBadSnapshot
			}
			deadline, ok := addInt(frame, snapshot.DropRemaining)
			if !ok || deadline <= frame {
				return nil, ErrBadSnapshot
			}
			e.dropDeadline = deadline
		}
		entities[snapshot.ID] = e
	}
	return entities, nil
}

func validateStats(stats FenceStats) error {
	if stats.Landings < 0 || stats.Drops < 0 || stats.PassThroughs < 0 ||
		stats.Pushes < 0 || stats.PushClamps < 0 || stats.BudgetRejects < 0 {
		return ErrBadSnapshot
	}
	return nil
}

func (f *OneWayPlatformFence) expireDropsLocked() {
	for _, id := range sortedEntityIDs(f.entities) {
		e := f.entities[id]
		if e.dropDeadline <= 0 || f.frame < e.dropDeadline {
			continue
		}
		e.dropDeadline = 0
		e.grounded = false
		e.platform = ""

		var overlapping []*fencePlatform
		for _, platformID := range sortedPlatformIDs(f.platforms) {
			p := f.platforms[platformID]
			if spansOverlap(e.x, e.width, p.x, p.width) && feetInsideSlab(e.feetY, p) {
				overlapping = append(overlapping, p)
			}
		}
		if len(overlapping) == 0 {
			continue
		}

		leftTarget := new(big.Int).Sub(big.NewInt(int64(overlapping[0].x)), big.NewInt(int64(e.width)))
		rightTarget := new(big.Int).Add(big.NewInt(int64(overlapping[0].x)), big.NewInt(int64(overlapping[0].width)))
		for _, p := range overlapping[1:] {
			if l := new(big.Int).Sub(big.NewInt(int64(p.x)), big.NewInt(int64(e.width))); l.Cmp(leftTarget) < 0 {
				leftTarget.Set(l)
			}
			if r := new(big.Int).Add(big.NewInt(int64(p.x)), big.NewInt(int64(p.width))); r.Cmp(rightTarget) > 0 {
				rightTarget.Set(r)
			}
		}
		current := big.NewInt(int64(e.x))
		leftDistance := new(big.Int).Sub(current, leftTarget)
		rightDistance := new(big.Int).Sub(rightTarget, current)
		direction := -1
		need := new(big.Int).Set(leftDistance)
		if rightDistance.Cmp(leftDistance) < 0 {
			direction = 1
			need.Set(rightDistance)
		}
		if need.Sign() <= 0 {
			continue
		}
		maxPush := f.cfg.MaxPushOut
		if maxPush < 0 {
			maxPush = 0
		}
		actual := new(big.Int).Set(need)
		clamped := false
		maxPushBig := big.NewInt(int64(maxPush))
		if actual.Cmp(maxPushBig) > 0 {
			actual.Set(maxPushBig)
			clamped = true
		}
		if actual.Sign() <= 0 {
			if clamped {
				f.stats.PushClamps++
			}
			continue
		}
		next := new(big.Int).Set(current)
		if direction > 0 {
			next.Add(next, actual)
		} else {
			next.Sub(next, actual)
		}
		minBound := big.NewInt(int64(minInt()))
		maxBound := big.NewInt(int64(maxInt()))
		if next.Cmp(minBound) < 0 {
			next.Set(minBound)
			clamped = true
		} else if next.Cmp(maxBound) > 0 {
			next.Set(maxBound)
			clamped = true
		}
		if clamped {
			actual.Abs(new(big.Int).Sub(next, current))
			f.stats.PushClamps++
		}
		if actual.Sign() <= 0 {
			continue
		}
		e.x = int(next.Int64())
		e.pushDir = direction
		f.stats.Pushes++
	}
}

func (f *OneWayPlatformFence) crossedPlatforms(oldX, newX, oldFeet, newFeet, width int) []*fencePlatform {
	if oldFeet == newFeet {
		return nil
	}
	var crossed []*fencePlatform
	for _, id := range sortedPlatformIDs(f.platforms) {
		p := f.platforms[id]
		if !sweptSpansOverlap(oldX, newX, width, p.x, p.width) {
			continue
		}
		if feetCrossTop(oldFeet, newFeet, p.topY) {
			crossed = append(crossed, p)
		}
	}
	return crossed
}

func (f *OneWayPlatformFence) highestCrossedPlatform(x, width, oldFeet, newFeet int) *fencePlatform {
	if newFeet < oldFeet {
		return nil
	}
	for _, id := range sortedPlatformIDs(f.platforms) {
		p := f.platforms[id]
		if !spansOverlap(x, width, p.x, p.width) {
			continue
		}
		if int64(oldFeet) <= int64(p.topY) && int64(newFeet) >= int64(p.topY) {
			return p
		}
	}
	return nil
}

func sortedPlatformIDs(platforms map[string]*fencePlatform) []string {
	ids := make([]string, 0, len(platforms))
	for id := range platforms {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool {
		left, right := platforms[ids[i]], platforms[ids[j]]
		if left.topY != right.topY {
			return left.topY < right.topY
		}
		return ids[i] < ids[j]
	})
	return ids
}

func sortedEntityIDs(entities map[string]*fenceEntity) []string {
	ids := make([]string, 0, len(entities))
	for id := range entities {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

func spansOverlap(x, width, px, pw int) bool {
	if width <= 0 || pw <= 0 {
		return false
	}
	return int64(x) < int64(px)+int64(pw) && int64(px) < int64(x)+int64(width)
}

func sweptSpansOverlap(oldX, newX, width, px, pw int) bool {
	if width <= 0 || pw <= 0 {
		return false
	}
	left := oldX
	if newX < left {
		left = newX
	}
	right := oldX + width
	if newX+width > right {
		right = newX + width
	}
	return int64(left) < int64(px)+int64(pw) && int64(px) < int64(right)
}

func intervalOverlaps(a0, a1, b0, b1 int) bool {
	return int64(a0) < int64(b1) && int64(b0) < int64(a1)
}

func feetCrossTop(oldFeet, newFeet, topY int) bool {
	if oldFeet <= newFeet {
		return int64(topY) >= int64(oldFeet) && int64(topY) <= int64(newFeet)
	}
	return int64(topY) >= int64(newFeet) && int64(topY) <= int64(oldFeet)
}

func feetInsideSlab(feetY int, p *fencePlatform) bool {
	return int64(feetY) >= int64(p.topY) && int64(feetY) < int64(p.topY)+int64(p.thickness)
}

func addInt(a, b int) (int, bool) {
	if b > 0 && a > maxInt()-b {
		return 0, false
	}
	if b < 0 && a < minInt()-b {
		return 0, false
	}
	return a + b, true
}

func spanFits(start, length int) bool {
	return length > 0 && start <= maxInt()-length
}

func minInt() int {
	return -maxInt() - 1
}

func maxInt() int {
	return int(^uint(0) >> 1)
}
