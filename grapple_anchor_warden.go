package task

import (
	"encoding/json"
	"errors"
	"math"
	"sort"
	"sync"
)

var errNotImplemented = errors.New("not implemented")

// Errors reported while registering anchors, firing the hook, reeling and
// moving snapshots between wardens.
var (
	ErrInvalidRequest  = errors.New("invalid request")
	ErrFrameRegression = errors.New("frame regression")
	ErrDuplicateAnchor = errors.New("duplicate anchor")
	ErrUnknownAnchor   = errors.New("unknown anchor")
	ErrAnchorFull      = errors.New("anchor occupancy full")
	ErrDuplicateClaim  = errors.New("duplicate anchor claim")
	ErrClaimNotFound   = errors.New("anchor claim not found")
	ErrAlreadyAttached = errors.New("hook already attached")
	ErrNotAttached     = errors.New("hook not attached")
	ErrCooldown        = errors.New("hook on cooldown")
	ErrNoAnchor        = errors.New("no usable anchor")
	ErrRopeTooShort    = errors.New("rope shorter than the minimum")
	ErrRopeTooLong     = errors.New("rope longer than the maximum")
	ErrBadSnapshot     = errors.New("bad grapple snapshot")
)

// GrapplePhase is the phase of the hook.
type GrapplePhase int

const (
	// GrappleIdle means no rope is attached.
	GrappleIdle GrapplePhase = iota
	// GrappleAttached means the hook is attached and swinging.
	GrappleAttached
)

// String renders the grapple phase for diagnostics.
func (p GrapplePhase) String() string {
	switch p {
	case GrappleIdle:
		return "idle"
	case GrappleAttached:
		return "attached"
	default:
		return "unknown"
	}
}

// AnchorSpec is one registered grapple anchor.
type AnchorSpec struct {
	ID       string
	X        int
	Y        int
	Priority int
	Visible  bool
	Capacity int
}

// AnchorClaim is one occupancy claim on an anchor.
type AnchorClaim struct {
	AnchorID string
	OwnerID  string
	Priority int
}

// Velocity is a planar velocity.
type Velocity struct {
	X int
	Y int
}

// GrappleConfig carries the range, rope and occupancy bounds of one warden.
type GrappleConfig struct {
	MaxRange       int
	MaxAngleDeg    int
	AnchorCapacity int
	MinRope        int
	MaxRope        int
	PullBreakLimit int
	CooldownFrames int
	HookPriority   int
}

// FireRequest is one hook launch at one logical frame.
type FireRequest struct {
	Frame int
	AimX  int
	AimY  int
}

// FireResult reports an accepted hook launch.
type FireResult struct {
	Frame         int
	AnchorID      string
	RopeLength    int
	Score         int
	CooldownUntil int
}

// RopeState reports the rope after a reel action.
type RopeState struct {
	AnchorID   string
	RopeLength int
	MinRope    int
	MaxRope    int
}

// SwingState reports the swing phase after one rotation.
type SwingState struct {
	AnchorID     string
	PhaseDegrees int
	RopeLength   int
}

// BreakReport reports a detached rope.
type BreakReport struct {
	AnchorID      string
	Frame         int
	Reason        string
	Broke         bool
	Velocity      Velocity
	CooldownUntil int
}

// GrappleStats reports cumulative counters plus current hook values.
type GrappleStats struct {
	Fires         int
	FireFailures  int
	Attachments   int
	Breaks        int
	Reels         int
	Swings        int
	Frame         int
	Phase         GrapplePhase
	RopeLength    int
	CooldownUntil int
}

// GrappleAnchorWarden owns anchor selection, rope length, occupancy and swing
// state.
type GrappleAnchorWarden struct {
	mu sync.Mutex

	cfg   GrappleConfig
	frame int

	anchors map[string]AnchorSpec
	claims  map[string]map[string]int

	phase         GrapplePhase
	anchorID      string
	ropeLength    int
	phaseDegrees  int
	velocity      Velocity
	cooldownUntil int

	fires        int
	fireFailures int
	attachments  int
	breaks       int
	reels        int
	swings       int
}

// reservedWardenOwner is the claim owner used for the warden's own attached
// hook. It is never reachable through the public Occupy/Release API.
const reservedWardenOwner = "\x00grapple-warden-hook"

const (
	grappleSnapshotMagic   = "gsb-batch67-go-game-dev-08-grapple"
	grappleSnapshotVersion = 1
)

// grappleCandidate is one eligible anchor with its derived values.
type grappleCandidate struct {
	spec    AnchorSpec
	dist    int
	score   int
	bearing int
}

// grappleClaimRecord is the flat, serialisable form of one occupancy claim.
type grappleClaimRecord struct {
	AnchorID string `json:"anchor_id"`
	OwnerID  string `json:"owner_id"`
	Priority int    `json:"priority"`
}

// grappleSnapshotDTO is the versioned, self-contained persisted state.
type grappleSnapshotDTO struct {
	Magic         string               `json:"magic"`
	Version       int                  `json:"version"`
	Cfg           GrappleConfig        `json:"cfg"`
	Frame         int                  `json:"frame"`
	Anchors       []AnchorSpec         `json:"anchors"`
	Claims        []grappleClaimRecord `json:"claims"`
	Phase         GrapplePhase         `json:"phase"`
	AnchorID      string               `json:"anchor_id"`
	RopeLength    int                  `json:"rope_length"`
	PhaseDegrees  int                  `json:"phase_degrees"`
	Velocity      Velocity             `json:"velocity"`
	CooldownUntil int                  `json:"cooldown_until"`
	Fires         int                  `json:"fires"`
	FireFailures  int                  `json:"fire_failures"`
	Attachments   int                  `json:"attachments"`
	Breaks        int                  `json:"breaks"`
	Reels         int                  `json:"reels"`
	Swings        int                  `json:"swings"`
}

// integerDistance returns the integerised Euclidean distance from the aim
// origin (0,0) to an anchor. The same value drives range filtering, rope
// length and the selection score so all budgets speak one integer unit.
func integerDistance(x, y int) int {
	return int(math.Hypot(float64(x), float64(y)))
}

// bearingDegrees returns the absolute bearing of an anchor from the aim
// origin, normalised to [0,360).
func bearingDegrees(x, y int) int {
	if x == 0 && y == 0 {
		return 0
	}
	degrees := int(math.Atan2(float64(y), float64(x))*180.0/math.Pi) % 360
	if degrees < 0 {
		degrees += 360
	}
	return degrees
}

// angleBetweenDegrees returns the unsigned angle in [0,180] between the aim
// vector and the anchor vector. Zero-length vectors are treated as aligned.
func angleBetweenDegrees(aimX, aimY, anchorX, anchorY int) float64 {
	if (aimX == 0 && aimY == 0) || (anchorX == 0 && anchorY == 0) {
		return 0
	}
	ax, ay := float64(aimX), float64(aimY)
	bx, by := float64(anchorX), float64(anchorY)
	cross := ax*by - ay*bx
	dot := ax*bx + ay*by
	return math.Abs(math.Atan2(cross, dot) * 180.0 / math.Pi)
}

// normalizeDegrees wraps a phase delta/value into [0,360).
func normalizeDegrees(degrees int) int {
	degrees %= 360
	if degrees < 0 {
		degrees += 360
	}
	return degrees
}

// nextRopeLength applies a signed reel delta (positive shortens) and enforces
// the rope budget. On rejection it returns the unchanged current length with
// the boundary error; the caller never commits the candidate.
func nextRopeLength(current, delta, minRope, maxRope int) (int, error) {
	var candidate int64
	switch {
	case delta >= 0:
		candidate = int64(current) - int64(delta)
	case delta == math.MinInt:
		// Lengthening by the most negative int would overflow negation; treat
		// it as an arbitrarily large payout that the max bound rejects.
		candidate = int64(maxRope) + 1
	default:
		candidate = int64(current) + int64(-delta)
	}
	if candidate < int64(minRope) {
		return current, ErrRopeTooShort
	}
	if candidate > int64(maxRope) {
		return current, ErrRopeTooLong
	}
	return int(candidate), nil
}

// NewGrappleAnchorWarden builds a warden with the given bounds.
func NewGrappleAnchorWarden(cfg GrappleConfig) *GrappleAnchorWarden {
	return &GrappleAnchorWarden{
		cfg:     cfg,
		anchors: make(map[string]AnchorSpec),
		claims:  make(map[string]map[string]int),
	}
}

// Config returns the bounds the warden was built with.
func (w *GrappleAnchorWarden) Config() GrappleConfig {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.cfg
}

// Frame returns the current logical frame.
func (w *GrappleAnchorWarden) Frame() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.frame
}

// RegisterAnchor registers one anchor.
func (w *GrappleAnchorWarden) RegisterAnchor(spec AnchorSpec) error {
	w.mu.Lock()
	defer w.mu.Unlock()

	if spec.ID == "" {
		return ErrInvalidRequest
	}
	if spec.Priority < 0 || spec.Capacity < 0 {
		return ErrInvalidRequest
	}
	if _, exists := w.anchors[spec.ID]; exists {
		return ErrDuplicateAnchor
	}
	w.anchors[spec.ID] = spec
	if w.claims[spec.ID] == nil {
		w.claims[spec.ID] = make(map[string]int)
	}
	return nil
}

// RemoveAnchor destroys one anchor and releases its claims. While the warden
// is attached to it the rope is torn down immediately; velocity and the
// cooldown endpoint are preserved.
func (w *GrappleAnchorWarden) RemoveAnchor(id string) error {
	w.mu.Lock()
	defer w.mu.Unlock()

	if _, exists := w.anchors[id]; !exists {
		return ErrUnknownAnchor
	}
	if w.phase == GrappleAttached && w.anchorID == id {
		w.teardownAttachmentLocked("anchor-removed", true)
	}
	delete(w.anchors, id)
	delete(w.claims, id)
	return nil
}

// Occupy records an occupancy claim from another owner. A claim whose
// priority is strictly higher than the warden's current hook claim evicts
// the attached rope and takes the freed slot; equal/lower claims obey the
// capacity budget and never preempt existing holders.
func (w *GrappleAnchorWarden) Occupy(claim AnchorClaim) error {
	w.mu.Lock()
	defer w.mu.Unlock()

	if claim.AnchorID == "" || claim.OwnerID == "" {
		return ErrInvalidRequest
	}
	spec, exists := w.anchors[claim.AnchorID]
	if !exists {
		return ErrUnknownAnchor
	}

	bucket := w.claims[claim.AnchorID]
	if bucket == nil {
		bucket = make(map[string]int)
		w.claims[claim.AnchorID] = bucket
	}
	if _, duplicate := bucket[claim.OwnerID]; duplicate {
		return ErrDuplicateClaim
	}

	if w.phase == GrappleAttached && w.anchorID == claim.AnchorID {
		hookPriority := w.cfg.HookPriority
		if stored, ok := bucket[reservedWardenOwner]; ok {
			hookPriority = stored
		}
		if claim.Priority > hookPriority {
			// Atomic preemption of the hook slot: detach first (which releases
			// the warden claim), then re-fetch the bucket before accounting.
			w.teardownAttachmentLocked("higher-priority-claim", true)
			bucket = w.claims[claim.AnchorID]
			if bucket == nil {
				bucket = make(map[string]int)
				w.claims[claim.AnchorID] = bucket
			}
		}
	}

	if len(bucket) >= spec.Capacity {
		return ErrAnchorFull
	}
	bucket[claim.OwnerID] = claim.Priority
	return nil
}

// Release removes one occupancy claim.
func (w *GrappleAnchorWarden) Release(anchorID, ownerID string) error {
	w.mu.Lock()
	defer w.mu.Unlock()

	if anchorID == "" || ownerID == "" {
		return ErrInvalidRequest
	}
	bucket, exists := w.claims[anchorID]
	if !exists {
		if _, known := w.anchors[anchorID]; !known {
			return ErrUnknownAnchor
		}
		return ErrClaimNotFound
	}
	if _, present := bucket[ownerID]; !present {
		return ErrClaimNotFound
	}
	delete(bucket, ownerID)
	if len(bucket) == 0 {
		delete(w.claims, anchorID)
	}
	return nil
}

// selectCandidate returns the highest-scoring eligible anchor. The caller
// must hold w.mu; selection and the later claim write happen in the same
// critical section, so occupancy and attachment are one atomic step.
func (w *GrappleAnchorWarden) selectCandidate(req FireRequest) (grappleCandidate, bool) {
	var best grappleCandidate
	haveBest := false
	for _, spec := range w.anchors {
		if !spec.Visible {
			continue
		}
		dist := integerDistance(spec.X, spec.Y)
		if dist > w.cfg.MaxRange {
			continue
		}
		if angleBetweenDegrees(req.AimX, req.AimY, spec.X, spec.Y) > float64(w.cfg.MaxAngleDeg)+1e-9 {
			continue
		}
		bucket := w.claims[spec.ID]
		if len(bucket) >= spec.Capacity {
			continue
		}
		candidate := grappleCandidate{
			spec:    spec,
			dist:    dist,
			score:   spec.Priority*100 - dist,
			bearing: bearingDegrees(spec.X, spec.Y),
		}
		if !haveBest || candidate.score > best.score ||
			(candidate.score == best.score && candidate.spec.ID < best.spec.ID) {
			best = candidate
			haveBest = true
		}
	}
	if !haveBest {
		return grappleCandidate{}, false
	}
	return best, true
}

// addWardenClaimLocked records the hook's own occupancy slot. Caller holds
// w.mu.
func (w *GrappleAnchorWarden) addWardenClaimLocked(anchorID string) {
	bucket := w.claims[anchorID]
	if bucket == nil {
		bucket = make(map[string]int)
		w.claims[anchorID] = bucket
	}
	bucket[reservedWardenOwner] = w.cfg.HookPriority
}

// removeWardenClaimLocked releases the hook's own occupancy slot. Caller
// holds w.mu.
func (w *GrappleAnchorWarden) removeWardenClaimLocked(anchorID string) {
	bucket := w.claims[anchorID]
	if bucket == nil {
		return
	}
	delete(bucket, reservedWardenOwner)
	if len(bucket) == 0 {
		delete(w.claims, anchorID)
	}
}

// teardownAttachmentLocked clears the active rope and releases its slot.
// Velocity and cooldownUntil are intentionally untouched so breaks preserve
// momentum and never refund or shorten the cooldown. Caller holds w.mu.
func (w *GrappleAnchorWarden) teardownAttachmentLocked(reason string, broke bool) BreakReport {
	anchorID := w.anchorID
	report := BreakReport{
		AnchorID:      anchorID,
		Frame:         w.frame,
		Reason:        reason,
		Broke:         broke,
		Velocity:      w.velocity,
		CooldownUntil: w.cooldownUntil,
	}
	if anchorID != "" {
		w.removeWardenClaimLocked(anchorID)
	}
	w.phase = GrappleIdle
	w.anchorID = ""
	w.ropeLength = 0
	w.phaseDegrees = 0
	if broke {
		w.breaks++
	}
	return report
}

// Fire selects an anchor, occupies it and attaches the rope in one atomic
// step. A rejected launch never writes an occupancy claim and never moves
// the cooldown endpoint.
func (w *GrappleAnchorWarden) Fire(req FireRequest) (FireResult, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	if req.Frame < 0 {
		return FireResult{}, ErrInvalidRequest
	}
	if req.AimX == 0 && req.AimY == 0 {
		return FireResult{}, ErrInvalidRequest
	}
	if req.Frame < w.frame {
		return FireResult{}, ErrFrameRegression
	}
	// A forward request advances the logical clock even when a state or
	// cooldown gate rejects the launch; the cooldown endpoint itself is only
	// written by a successful attachment.
	w.frame = req.Frame

	if w.phase == GrappleAttached {
		return FireResult{}, ErrAlreadyAttached
	}
	if req.Frame < w.cooldownUntil {
		return FireResult{}, ErrCooldown
	}

	pick, usable := w.selectCandidate(req)
	if !usable {
		w.fireFailures++
		return FireResult{}, ErrNoAnchor
	}

	// Occupancy and attachment commit together under the same lock that
	// performed the capacity read, so concurrent fires cannot overbook.
	w.addWardenClaimLocked(pick.spec.ID)
	w.phase = GrappleAttached
	w.anchorID = pick.spec.ID
	w.ropeLength = pick.dist
	w.phaseDegrees = pick.bearing
	w.cooldownUntil = req.Frame + w.cfg.CooldownFrames
	w.fires++
	w.attachments++

	return FireResult{
		Frame:         req.Frame,
		AnchorID:      pick.spec.ID,
		RopeLength:    pick.dist,
		Score:         pick.score,
		CooldownUntil: w.cooldownUntil,
	}, nil
}

// Reel shortens the rope for positive delta and lengthens it for negative.
// Crossing either rope bound rejects the action and leaves the length intact.
func (w *GrappleAnchorWarden) Reel(delta int) (RopeState, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	if w.phase != GrappleAttached {
		return RopeState{}, ErrNotAttached
	}
	length, err := nextRopeLength(w.ropeLength, delta, w.cfg.MinRope, w.cfg.MaxRope)
	if err != nil {
		return RopeState{}, err
	}
	w.ropeLength = length
	w.reels++
	return RopeState{
		AnchorID:   w.anchorID,
		RopeLength: w.ropeLength,
		MinRope:    w.cfg.MinRope,
		MaxRope:    w.cfg.MaxRope,
	}, nil
}

// Swing rotates the swing phase around the anchor and normalises the result
// into [0,360). A single increment beyond one full turn is rejected.
func (w *GrappleAnchorWarden) Swing(degrees int) (SwingState, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	if w.phase != GrappleAttached {
		return SwingState{}, ErrNotAttached
	}
	if degrees < -360 || degrees > 360 {
		return SwingState{}, ErrInvalidRequest
	}
	w.phaseDegrees = normalizeDegrees(w.phaseDegrees + degrees)
	w.swings++
	return SwingState{
		AnchorID:     w.anchorID,
		PhaseDegrees: w.phaseDegrees,
		RopeLength:   w.ropeLength,
	}, nil
}

// ApplyPull resolves an external pull on the rope. A pull strictly above
// PullBreakLimit tears the rope down; the velocity is kept and the cooldown
// is not refunded.
func (w *GrappleAnchorWarden) ApplyPull(pull int) (BreakReport, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	if w.phase != GrappleAttached {
		return BreakReport{}, ErrNotAttached
	}
	if pull > w.cfg.PullBreakLimit {
		return w.teardownAttachmentLocked("pull", true), nil
	}
	return BreakReport{
		AnchorID:      w.anchorID,
		Frame:         w.frame,
		Reason:        "pull",
		Broke:         false,
		Velocity:      w.velocity,
		CooldownUntil: w.cooldownUntil,
	}, nil
}

// Detach releases the rope with the supplied reason.
func (w *GrappleAnchorWarden) Detach(reason string) (BreakReport, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	if w.phase != GrappleAttached || w.anchorID == "" {
		return BreakReport{}, ErrNotAttached
	}
	return w.teardownAttachmentLocked(reason, false), nil
}

// SetVelocity writes the player velocity used across detachments.
func (w *GrappleAnchorWarden) SetVelocity(v Velocity) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.velocity = v
	return nil
}

// Velocity returns the current player velocity.
func (w *GrappleAnchorWarden) Velocity() Velocity {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.velocity
}

// State returns the current hook phase.
func (w *GrappleAnchorWarden) State() GrapplePhase {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.phase
}

// AttachedAnchor returns the attached anchor identifier when one exists.
func (w *GrappleAnchorWarden) AttachedAnchor() (string, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.phase == GrappleAttached && w.anchorID != "" {
		return w.anchorID, true
	}
	return "", false
}

// RopeLength returns the current rope length.
func (w *GrappleAnchorWarden) RopeLength() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.ropeLength
}

// PhaseDegrees returns the current swing phase in degrees.
func (w *GrappleAnchorWarden) PhaseDegrees() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.phaseDegrees
}

// CooldownRemaining reports how many frames of cooldown remain against the
// current logical frame.
func (w *GrappleAnchorWarden) CooldownRemaining() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.cooldownUntil > w.frame {
		return w.cooldownUntil - w.frame
	}
	return 0
}

// Snapshot exports the full warden state as a versioned JSON document whose
// scalar values are stored absolutely, so a restore continues the swing
// instead of re-launching.
func (w *GrappleAnchorWarden) Snapshot() ([]byte, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	dto := grappleSnapshotDTO{
		Magic:         grappleSnapshotMagic,
		Version:       grappleSnapshotVersion,
		Cfg:           w.cfg,
		Frame:         w.frame,
		Phase:         w.phase,
		AnchorID:      w.anchorID,
		RopeLength:    w.ropeLength,
		PhaseDegrees:  w.phaseDegrees,
		Velocity:      w.velocity,
		CooldownUntil: w.cooldownUntil,
		Fires:         w.fires,
		FireFailures:  w.fireFailures,
		Attachments:   w.attachments,
		Breaks:        w.breaks,
		Reels:         w.reels,
		Swings:        w.swings,
	}

	anchorIDs := make([]string, 0, len(w.anchors))
	for id := range w.anchors {
		anchorIDs = append(anchorIDs, id)
	}
	sort.Strings(anchorIDs)
	for _, id := range anchorIDs {
		dto.Anchors = append(dto.Anchors, w.anchors[id])
	}

	anchorIDs = anchorIDs[:0]
	for id := range w.claims {
		anchorIDs = append(anchorIDs, id)
	}
	sort.Strings(anchorIDs)
	for _, anchorID := range anchorIDs {
		ownerIDs := make([]string, 0, len(w.claims[anchorID]))
		for ownerID := range w.claims[anchorID] {
			ownerIDs = append(ownerIDs, ownerID)
		}
		sort.Strings(ownerIDs)
		for _, ownerID := range ownerIDs {
			dto.Claims = append(dto.Claims, grappleClaimRecord{
				AnchorID: anchorID,
				OwnerID:  ownerID,
				Priority: w.claims[anchorID][ownerID],
			})
		}
	}

	data, err := json.Marshal(dto)
	if err != nil {
		return nil, err
	}
	return data, nil
}

// Restore replaces the full warden state from a snapshot. Any malformed or
// inconsistent document returns ErrBadSnapshot without mutating the warden.
func (w *GrappleAnchorWarden) Restore(data []byte) error {
	if len(data) == 0 {
		return ErrBadSnapshot
	}
	var dto grappleSnapshotDTO
	if err := json.Unmarshal(data, &dto); err != nil {
		return ErrBadSnapshot
	}
	if dto.Magic != grappleSnapshotMagic || dto.Version != grappleSnapshotVersion {
		return ErrBadSnapshot
	}
	if dto.Frame < 0 || dto.CooldownUntil < 0 {
		return ErrBadSnapshot
	}
	if dto.Phase != GrappleIdle && dto.Phase != GrappleAttached {
		return ErrBadSnapshot
	}

	anchors := make(map[string]AnchorSpec, len(dto.Anchors))
	for _, spec := range dto.Anchors {
		if spec.ID == "" || spec.Priority < 0 || spec.Capacity < 0 {
			return ErrBadSnapshot
		}
		if _, duplicate := anchors[spec.ID]; duplicate {
			return ErrBadSnapshot
		}
		anchors[spec.ID] = spec
	}

	claims := make(map[string]map[string]int)
	for _, record := range dto.Claims {
		if record.AnchorID == "" || record.OwnerID == "" {
			return ErrBadSnapshot
		}
		if _, known := anchors[record.AnchorID]; !known {
			return ErrBadSnapshot
		}
		bucket := claims[record.AnchorID]
		if bucket == nil {
			bucket = make(map[string]int)
			claims[record.AnchorID] = bucket
		}
		if _, duplicate := bucket[record.OwnerID]; duplicate {
			return ErrBadSnapshot
		}
		bucket[record.OwnerID] = record.Priority
	}

	if dto.Phase == GrappleAttached {
		if dto.AnchorID == "" {
			return ErrBadSnapshot
		}
		if _, known := anchors[dto.AnchorID]; !known {
			return ErrBadSnapshot
		}
		if dto.RopeLength < 0 || dto.PhaseDegrees < 0 || dto.PhaseDegrees >= 360 {
			return ErrBadSnapshot
		}
	} else if dto.AnchorID != "" || dto.RopeLength != 0 || dto.PhaseDegrees != 0 {
		return ErrBadSnapshot
	}

	w.mu.Lock()
	defer w.mu.Unlock()
	w.cfg = dto.Cfg
	w.frame = dto.Frame
	w.anchors = anchors
	w.claims = claims
	w.phase = dto.Phase
	w.anchorID = dto.AnchorID
	w.ropeLength = dto.RopeLength
	w.phaseDegrees = dto.PhaseDegrees
	w.velocity = dto.Velocity
	w.cooldownUntil = dto.CooldownUntil
	w.fires = dto.Fires
	w.fireFailures = dto.FireFailures
	w.attachments = dto.Attachments
	w.breaks = dto.Breaks
	w.reels = dto.Reels
	w.swings = dto.Swings
	return nil
}

// Stats reports cumulative counters plus current hook values.
func (w *GrappleAnchorWarden) Stats() GrappleStats {
	w.mu.Lock()
	defer w.mu.Unlock()
	return GrappleStats{
		Fires:         w.fires,
		FireFailures:  w.fireFailures,
		Attachments:   w.attachments,
		Breaks:        w.breaks,
		Reels:         w.reels,
		Swings:        w.swings,
		Frame:         w.frame,
		Phase:         w.phase,
		RopeLength:    w.ropeLength,
		CooldownUntil: w.cooldownUntil,
	}
}
