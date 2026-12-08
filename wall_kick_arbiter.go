package task

import (
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"sync"
)

// Errors reported while registering walls, adjudicating wall kicks and moving
// snapshots between arbiters.
var (
	ErrInvalidRequest  = errors.New("invalid request")
	ErrFrameRegression = errors.New("frame regression")
	ErrGrounded        = errors.New("player is grounded")
	ErrAlreadyAirborne = errors.New("already airborne")
	ErrAlreadyGrounded = errors.New("already grounded")
	ErrUnknownWall     = errors.New("unknown wall")
	ErrDuplicateWall   = errors.New("duplicate wall")
	ErrNormalMismatch  = errors.New("normal does not match registered wall")
	ErrOutOfRange      = errors.New("wall contact out of range")
	ErrNoApproach      = errors.New("input does not point at the wall")
	ErrWallLocked      = errors.New("wall is locked")
	ErrWallExhausted   = errors.New("wall kick budget exhausted")
	ErrFrameBudget     = errors.New("frame kick budget exhausted")
	ErrBadSnapshot     = errors.New("bad wall kick snapshot")
)

// WallSpec is one registered wall contact surface.
type WallSpec struct {
	ID      string
	PosX    int
	NormalX int
}

// WallState reports the accounting of one wall.
type WallState struct {
	ID            string
	PosX          int
	NormalX       int
	Used          int
	Remaining     int
	LockUntil     int
	LockRemaining int
}

// KickRequest is one wall kick submission at one logical frame.
type KickRequest struct {
	Frame    int
	WallID   string
	NormalX  int
	Distance int
	InputX   int
}

// KickResult reports an accepted wall kick.
type KickResult struct {
	WallID    string
	Frame     int
	ImpulseX  int
	ImpulseY  int
	Used      int
	Remaining int
	LockUntil int
}

// WallStats reports cumulative counters plus the current air state.
type WallStats struct {
	Kicks        int
	Rejected     int
	Landings     int
	Alternations int
	Exhaustions  int
	Frame        int
	Airborne     bool
}

// WallConfig carries the kick budget, lock window and wall grouping bounds.
type WallConfig struct {
	MaxSameWall      int
	WallLockFrames   int
	GapThreshold     int
	KickImpulse      int
	UpImpulse        int
	ContactRange     int
	MaxKicksPerFrame int
}

const wallSnapshotMagic = "gsb-batch67-go-game-dev-07-wall-kick"
const wallSnapshotVersion = 1

type wallSnapshot struct {
	Magic        string         `json:"magic"`
	Version      int            `json:"version"`
	Config       WallConfig     `json:"config"`
	Frame        int            `json:"frame"`
	Airborne     bool           `json:"airborne"`
	Walls        []WallSpec     `json:"walls"`
	Used         map[string]int `json:"used"`
	Locks        map[string]int `json:"locks"`
	KickFrames   map[int]int    `json:"kick_frames"`
	LastWall     string         `json:"last_wall"`
	LastUsed     int            `json:"last_used"`
	Kicks        int            `json:"kicks"`
	Rejected     int            `json:"rejected"`
	Landings     int            `json:"landings"`
	Alternations int            `json:"alternations"`
	Exhaustions  int            `json:"exhaustions"`
}

// WallKickArbiter owns wall registration, per-wall kick counts, wall groups
// and lock windows.
type WallKickArbiter struct {
	mu sync.Mutex

	cfg      WallConfig
	frame    int
	airborne bool

	walls          map[string]WallSpec
	used           map[string]int
	locks          map[string]int
	kicksInFrame   map[int]int
	lastWall       string
	lastUsed       int
	clusterByWall  map[string]string
	clusterMembers map[string][]string

	kicks        int
	rejected     int
	landings     int
	alternations int
	exhaustions  int
}

// NewWallKickArbiter builds an arbiter with the given bounds.
func NewWallKickArbiter(cfg WallConfig) *WallKickArbiter {
	a := &WallKickArbiter{
		cfg:            cfg,
		walls:          make(map[string]WallSpec),
		used:           make(map[string]int),
		locks:          make(map[string]int),
		kicksInFrame:   make(map[int]int),
		clusterByWall:  make(map[string]string),
		clusterMembers: make(map[string][]string),
	}
	a.rebuildClustersLocked()
	return a
}

// Config returns the bounds the arbiter was built with.
func (a *WallKickArbiter) Config() WallConfig {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.cfg
}

// Frame returns the current logical frame.
func (a *WallKickArbiter) Frame() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.frame
}

// Airborne reports whether the player is currently airborne.
func (a *WallKickArbiter) Airborne() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.airborne
}

func lockRemainingAt(deadline, frame int) int {
	if frame >= deadline {
		return 0
	}
	return deadline - frame
}

func budgetRemaining(maxSameWall, used int) int {
	if maxSameWall <= 0 {
		return 0
	}
	remaining := maxSameWall - used
	if remaining < 0 {
		return 0
	}
	return remaining
}

func cloneStringIntMap(input map[string]int) map[string]int {
	output := make(map[string]int, len(input))
	for key, value := range input {
		output[key] = value
	}
	return output
}

func cloneFrameIntMap(input map[int]int) map[int]int {
	output := make(map[int]int, len(input))
	for key, value := range input {
		output[key] = value
	}
	return output
}

func (a *WallKickArbiter) ensureMapsLocked() {
	if a.walls == nil {
		a.walls = make(map[string]WallSpec)
	}
	if a.used == nil {
		a.used = make(map[string]int)
	}
	if a.locks == nil {
		a.locks = make(map[string]int)
	}
	if a.kicksInFrame == nil {
		a.kicksInFrame = make(map[int]int)
	}
	if a.clusterByWall == nil || a.clusterMembers == nil {
		a.rebuildClustersLocked()
	}
}

// rebuildClustersLocked groups spatially adjacent wall surfaces. One-dimensional
// connected components are equivalent to transitive GapThreshold proximity.
// The caller must hold a.mu.
func (a *WallKickArbiter) rebuildClustersLocked() {
	specs := make([]WallSpec, 0, len(a.walls))
	for _, spec := range a.walls {
		specs = append(specs, spec)
	}
	sort.Slice(specs, func(i, j int) bool {
		if specs[i].PosX != specs[j].PosX {
			return specs[i].PosX < specs[j].PosX
		}
		return specs[i].ID < specs[j].ID
	})

	a.clusterByWall = make(map[string]string, len(specs))
	a.clusterMembers = make(map[string][]string)

	for start := 0; start < len(specs); {
		end := start + 1
		for end < len(specs) {
			previousX := specs[end-1].PosX
			currentX := specs[end].PosX
			near := false
			if a.cfg.GapThreshold >= 0 {
				if previousX <= currentX {
					near = currentX-previousX <= a.cfg.GapThreshold
				} else {
					near = previousX-currentX <= a.cfg.GapThreshold
				}
			}
			if !near {
				break
			}
			end++
		}

		groupID := "cluster:" + specs[start].ID
		members := make([]string, 0, end-start)
		for _, spec := range specs[start:end] {
			members = append(members, spec.ID)
			a.clusterByWall[spec.ID] = groupID
		}
		a.clusterMembers[groupID] = members
		start = end
	}
}

// clusterUsedLocked returns the shared budget consumption of the spatial group
// containing wallID. Distant walls form singleton groups and keep independent
// budgets, matching the explicit wall-alternation contract.
// The caller must hold a.mu.
func (a *WallKickArbiter) clusterUsedLocked(wallID string) int {
	groupID, ok := a.clusterByWall[wallID]
	if !ok {
		return a.used[wallID]
	}
	total := 0
	for _, memberID := range a.clusterMembers[groupID] {
		total += a.used[memberID]
	}
	return total
}

// SetAirborne switches the air state and clears wall accounting on landing.
func (a *WallKickArbiter) SetAirborne(airborne bool, frame int) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.ensureMapsLocked()

	if frame < 0 {
		return ErrInvalidRequest
	}
	if frame < a.frame {
		return ErrFrameRegression
	}
	a.frame = frame

	if airborne == a.airborne {
		if airborne {
			return ErrAlreadyAirborne
		}
		return ErrAlreadyGrounded
	}

	a.airborne = airborne
	if !airborne {
		a.landings++
		clear(a.used)
		clear(a.locks)
		a.lastWall = ""
		a.lastUsed = 0
	}
	return nil
}

// RegisterWall registers one wall surface.
func (a *WallKickArbiter) RegisterWall(spec WallSpec) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.ensureMapsLocked()

	if strings.TrimSpace(spec.ID) == "" {
		return ErrInvalidRequest
	}
	if spec.NormalX != 1 && spec.NormalX != -1 {
		return ErrInvalidRequest
	}
	if _, exists := a.walls[spec.ID]; exists {
		return ErrDuplicateWall
	}

	a.walls[spec.ID] = spec
	a.used[spec.ID] = 0
	a.locks[spec.ID] = 0
	a.rebuildClustersLocked()
	return nil
}

func (a *WallKickArbiter) wallStateLocked(id string) (WallState, bool) {
	spec, ok := a.walls[id]
	if !ok {
		return WallState{}, false
	}
	used := a.used[id]
	lockUntil := a.locks[id]
	return WallState{
		ID:            spec.ID,
		PosX:          spec.PosX,
		NormalX:       spec.NormalX,
		Used:          used,
		Remaining:     budgetRemaining(a.cfg.MaxSameWall, used),
		LockUntil:     lockUntil,
		LockRemaining: lockRemainingAt(lockUntil, a.frame),
	}, true
}

// WallState returns the accounting of one wall at the current frame.
func (a *WallKickArbiter) WallState(id string) (WallState, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.wallStateLocked(id)
}

// WallStates returns all registered walls ordered by identifier.
func (a *WallKickArbiter) WallStates() []WallState {
	a.mu.Lock()
	defer a.mu.Unlock()

	ids := make([]string, 0, len(a.walls))
	for id := range a.walls {
		ids = append(ids, id)
	}
	sort.Strings(ids)

	states := make([]WallState, 0, len(ids))
	for _, id := range ids {
		state, _ := a.wallStateLocked(id)
		states = append(states, state)
	}
	return states
}

func (a *WallKickArbiter) rejectKick(err error) (KickResult, error) {
	a.rejected++
	return KickResult{}, err
}

// Kick adjudicates one wall kick at its submission frame.
func (a *WallKickArbiter) Kick(req KickRequest) (KickResult, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.ensureMapsLocked()

	if req.Frame < 0 {
		return a.rejectKick(ErrInvalidRequest)
	}
	if req.Frame < a.frame {
		return a.rejectKick(ErrFrameRegression)
	}
	a.frame = req.Frame
	for oldFrame := range a.kicksInFrame {
		if oldFrame < req.Frame {
			delete(a.kicksInFrame, oldFrame)
		}
	}

	if strings.TrimSpace(req.WallID) == "" {
		return a.rejectKick(ErrInvalidRequest)
	}
	wall, ok := a.walls[req.WallID]
	if !ok {
		return a.rejectKick(ErrUnknownWall)
	}
	if req.NormalX != wall.NormalX {
		return a.rejectKick(ErrNormalMismatch)
	}
	if req.Distance < 0 {
		return a.rejectKick(ErrInvalidRequest)
	}
	if req.Distance > a.cfg.ContactRange {
		return a.rejectKick(ErrOutOfRange)
	}
	if req.InputX != wall.NormalX {
		return a.rejectKick(ErrNoApproach)
	}
	if !a.airborne {
		return a.rejectKick(ErrGrounded)
	}

	frameKicks := a.kicksInFrame[req.Frame]
	if frameKicks >= a.cfg.MaxKicksPerFrame {
		return a.rejectKick(ErrFrameBudget)
	}

	clusterUsedBefore := a.clusterUsedLocked(req.WallID)
	if a.cfg.MaxSameWall <= 0 || clusterUsedBefore >= a.cfg.MaxSameWall {
		a.exhaustions++
		return a.rejectKick(ErrWallExhausted)
	}

	lockUntil := a.locks[req.WallID]
	if req.Frame < lockUntil {
		return a.rejectKick(ErrWallLocked)
	}

	a.used[req.WallID]++
	usedOnWall := a.used[req.WallID]
	clusterUsedAfter := a.clusterUsedLocked(req.WallID)

	lockFrames := a.cfg.WallLockFrames
	if lockFrames < 0 {
		lockFrames = 0
	}
	newLockUntil := req.Frame + lockFrames
	a.locks[req.WallID] = newLockUntil
	a.kicksInFrame[req.Frame] = frameKicks + 1

	a.kicks++
	if a.lastWall != "" && a.lastWall != req.WallID {
		a.alternations++
	}
	a.lastWall = req.WallID
	a.lastUsed = usedOnWall

	return KickResult{
		WallID:    req.WallID,
		Frame:     req.Frame,
		ImpulseX:  -a.cfg.KickImpulse * wall.NormalX,
		ImpulseY:  a.cfg.UpImpulse,
		Used:      clusterUsedAfter,
		Remaining: budgetRemaining(a.cfg.MaxSameWall, clusterUsedAfter),
		LockUntil: newLockUntil,
	}, nil
}

// LockRemaining reports how many frames of lock remain on one wall.
func (a *WallKickArbiter) LockRemaining(wallID string, frame int) int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return lockRemainingAt(a.locks[wallID], frame)
}

func (a *WallKickArbiter) statsLocked() WallStats {
	return WallStats{
		Kicks:        a.kicks,
		Rejected:     a.rejected,
		Landings:     a.landings,
		Alternations: a.alternations,
		Exhaustions:  a.exhaustions,
		Frame:        a.frame,
		Airborne:     a.airborne,
	}
}

// Stats reports cumulative counters plus the current air state.
func (a *WallKickArbiter) Stats() WallStats {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.statsLocked()
}

func (a *WallKickArbiter) snapshotLocked() wallSnapshot {
	ids := make([]string, 0, len(a.walls))
	for id := range a.walls {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	walls := make([]WallSpec, 0, len(ids))
	for _, id := range ids {
		walls = append(walls, a.walls[id])
	}
	return wallSnapshot{
		Magic:        wallSnapshotMagic,
		Version:      wallSnapshotVersion,
		Config:       a.cfg,
		Frame:        a.frame,
		Airborne:     a.airborne,
		Walls:        walls,
		Used:         cloneStringIntMap(a.used),
		Locks:        cloneStringIntMap(a.locks),
		KickFrames:   cloneFrameIntMap(a.kicksInFrame),
		LastWall:     a.lastWall,
		LastUsed:     a.lastUsed,
		Kicks:        a.kicks,
		Rejected:     a.rejected,
		Landings:     a.landings,
		Alternations: a.alternations,
		Exhaustions:  a.exhaustions,
	}
}

// Snapshot exports the full arbiter state.
func (a *WallKickArbiter) Snapshot() ([]byte, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	data, err := json.Marshal(a.snapshotLocked())
	if err != nil {
		return nil, err
	}
	return data, nil
}

func validateWallSnapshot(snapshot *wallSnapshot) error {
	if snapshot.Magic != wallSnapshotMagic || snapshot.Version != wallSnapshotVersion {
		return ErrBadSnapshot
	}
	if snapshot.Frame < 0 {
		return ErrBadSnapshot
	}

	knownWalls := make(map[string]struct{}, len(snapshot.Walls))
	for _, spec := range snapshot.Walls {
		if strings.TrimSpace(spec.ID) == "" || (spec.NormalX != 1 && spec.NormalX != -1) {
			return ErrBadSnapshot
		}
		if _, duplicate := knownWalls[spec.ID]; duplicate {
			return ErrBadSnapshot
		}
		knownWalls[spec.ID] = struct{}{}
	}
	for wallID, used := range snapshot.Used {
		if _, known := knownWalls[wallID]; !known || used < 0 {
			return ErrBadSnapshot
		}
	}
	for wallID, lockUntil := range snapshot.Locks {
		if _, known := knownWalls[wallID]; !known || lockUntil < 0 {
			return ErrBadSnapshot
		}
	}
	for frame, count := range snapshot.KickFrames {
		if frame < 0 || count < 0 {
			return ErrBadSnapshot
		}
	}
	if snapshot.LastWall != "" {
		if _, known := knownWalls[snapshot.LastWall]; !known {
			return ErrBadSnapshot
		}
	}
	if snapshot.Kicks < 0 || snapshot.Rejected < 0 || snapshot.Landings < 0 ||
		snapshot.Alternations < 0 || snapshot.Exhaustions < 0 || snapshot.LastUsed < 0 {
		return ErrBadSnapshot
	}
	return nil
}

// Restore replaces the full arbiter state from a snapshot.
func (a *WallKickArbiter) Restore(data []byte) error {
	a.mu.Lock()
	defer a.mu.Unlock()

	var snapshot wallSnapshot
	if len(data) == 0 {
		return ErrBadSnapshot
	}
	if err := json.Unmarshal(data, &snapshot); err != nil {
		return ErrBadSnapshot
	}
	if err := validateWallSnapshot(&snapshot); err != nil {
		return err
	}

	a.cfg = snapshot.Config
	a.frame = snapshot.Frame
	a.airborne = snapshot.Airborne
	a.walls = make(map[string]WallSpec, len(snapshot.Walls))
	for _, spec := range snapshot.Walls {
		a.walls[spec.ID] = spec
	}
	a.used = cloneStringIntMap(snapshot.Used)
	a.locks = cloneStringIntMap(snapshot.Locks)
	a.kicksInFrame = cloneFrameIntMap(snapshot.KickFrames)
	a.lastWall = snapshot.LastWall
	a.lastUsed = snapshot.LastUsed
	a.kicks = snapshot.Kicks
	a.rejected = snapshot.Rejected
	a.landings = snapshot.Landings
	a.alternations = snapshot.Alternations
	a.exhaustions = snapshot.Exhaustions
	a.rebuildClustersLocked()
	return nil
}
