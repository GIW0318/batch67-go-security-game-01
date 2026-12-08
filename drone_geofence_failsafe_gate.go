package task

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"math"
	"sync"
)

// Errors reported while loading a fence, moving the aircraft and moving the
// protection state through snapshots.
var (
	ErrInvalidRequest    = errors.New("invalid flight request")
	ErrInvalidConfig     = errors.New("invalid gate configuration")
	ErrStaleFence        = errors.New("fence generation is not newer")
	ErrBadFenceSignature = errors.New("fence signature does not match")
	ErrInvalidFence      = errors.New("invalid fence snapshot")
	ErrInvalidPose       = errors.New("invalid flight pose")
	ErrNoFence           = errors.New("no fence loaded")
	ErrBadSnapshot       = errors.New("malformed gate snapshot")
)

// Protection action labels returned by Evaluate.
const (
	ActionHold       = "hold"
	ActionDivert     = "divert"
	ActionDescend    = "descend"
	ActionLand       = "land"
	ActionReturnHome = "return-home"
	ActionRecheck    = "recheck"
)

// Airspace kind labels used by Zone.Kind and FlightStateView.ZoneKind.
const (
	ZoneKindAllow = "allow"
	ZoneKindLimit = "limit"
	ZoneKindNoFly = "no-fly"
)

const gateSnapshotVersion = 1

// FenceConfig carries the signature, the lookahead and the protection action
// budgets.
type FenceConfig struct {
	FenceSignature    string
	LookaheadSeconds  float64
	HomeX             float64
	HomeY             float64
	MaxAltitudeM      float64
	MinAltitudeM      float64
	DescendRateMps    float64
	MaxBorderAttempts int
	MaxLinkLosses     int
	MaxReturns        int
}

// Zone is one airspace region of a fence snapshot.
type Zone struct {
	ID           string
	Kind         string
	CenterX      float64
	CenterY      float64
	RadiusM      float64
	MaxAltitudeM float64
	FromSec      int64
	ToSec        int64
}

// FenceSnapshot is the signed version of the airspace layout.
type FenceSnapshot struct {
	Generation int64
	Zones      []Zone
	Signature  string
	ValidFrom  int64
	ValidTo    int64
}

// FlightPose is the position and velocity of the aircraft.
type FlightPose struct {
	X         float64
	Y         float64
	AltitudeM float64
	VelocityX float64
	VelocityY float64
}

// FenceDecision is the protection action selected by one evaluation.
type FenceDecision struct {
	Action     string
	ZoneID     string
	Generation int64
	AltitudeM  float64
	Reason     string
}

// FlightStateView is the externally visible flight and protection state.
type FlightStateView struct {
	Pose           FlightPose
	LinkUp         bool
	ZoneID         string
	ZoneKind       string
	Generation     int64
	FenceValid     bool
	BorderAttempts int
	LinkLosses     int
	Returns        int
	Landed         bool
	NeedsRecheck   bool
}

// FenceStats reports the accumulated counters of the gate.
type FenceStats struct {
	Fences         int
	Decisions      int
	BorderAttempts int
	LinkLosses     int
	Returns        int
	Landings       int
	Denied         int
}

// gateSnapshot is the versioned, self-contained persistence envelope.
type gateSnapshot struct {
	Version      int           `json:"version"`
	Now          int64         `json:"now"`
	Config       FenceConfig   `json:"config"`
	HasFence     bool          `json:"has_fence"`
	Fence        FenceSnapshot `json:"fence"`
	HasPose      bool          `json:"has_pose"`
	Pose         FlightPose    `json:"pose"`
	LinkUp       bool          `json:"link_up"`
	NeedsRecheck bool          `json:"needs_recheck"`
	Landed       bool          `json:"landed"`
	Stats        FenceStats    `json:"stats"`
}

// DroneGeofenceFailsafeGate owns the loaded fence, the flight pose and the
// protection counters.
type DroneGeofenceFailsafeGate struct {
	cfg FenceConfig

	mu sync.Mutex

	now int64

	hasFence bool
	fence    FenceSnapshot

	pose    FlightPose
	hasPose bool

	linkUp       bool
	needsRecheck bool
	landed       bool

	stats FenceStats
}

// NewDroneGeofenceFailsafeGate builds an empty gate with the given limits.
func NewDroneGeofenceFailsafeGate(cfg FenceConfig) *DroneGeofenceFailsafeGate {
	return &DroneGeofenceFailsafeGate{cfg: cfg, linkUp: true}
}

// Config returns the limits the gate was built with.
func (g *DroneGeofenceFailsafeGate) Config() FenceConfig {
	return g.cfg
}

// SetNow moves the logical clock used for fence validity and zone windows.
func (g *DroneGeofenceFailsafeGate) SetNow(now int64) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.now = now
}

func finiteValue(value float64) bool {
	return !math.IsNaN(value) && !math.IsInf(value, 0)
}

func validConfig(cfg FenceConfig) bool {
	return finiteValue(cfg.LookaheadSeconds) && cfg.LookaheadSeconds >= 0 &&
		finiteValue(cfg.MaxAltitudeM) && cfg.MaxAltitudeM > 0 &&
		finiteValue(cfg.MinAltitudeM) && cfg.MinAltitudeM >= 0 && cfg.MinAltitudeM <= cfg.MaxAltitudeM &&
		finiteValue(cfg.DescendRateMps) && cfg.DescendRateMps >= 0 &&
		finiteValue(cfg.HomeX) && finiteValue(cfg.HomeY) &&
		cfg.MaxBorderAttempts >= 0 && cfg.MaxLinkLosses >= 0 && cfg.MaxReturns >= 0
}

func validPose(pose FlightPose, cfg FenceConfig) bool {
	if !finiteValue(pose.X) || !finiteValue(pose.Y) || !finiteValue(pose.AltitudeM) ||
		!finiteValue(pose.VelocityX) || !finiteValue(pose.VelocityY) {
		return false
	}
	return pose.AltitudeM >= 0 && pose.AltitudeM <= cfg.MaxAltitudeM
}

func validateFence(snap *FenceSnapshot) error {
	if snap.ValidTo < snap.ValidFrom {
		return ErrInvalidFence
	}
	for i := range snap.Zones {
		zone := &snap.Zones[i]
		if !finiteValue(zone.CenterX) || !finiteValue(zone.CenterY) ||
			!finiteValue(zone.RadiusM) || !finiteValue(zone.MaxAltitudeM) {
			return ErrInvalidFence
		}
		if zone.RadiusM <= 0 || zone.MaxAltitudeM < 0 || zone.FromSec > zone.ToSec {
			return ErrInvalidFence
		}
		switch zone.Kind {
		case ZoneKindAllow, ZoneKindLimit, ZoneKindNoFly:
		default:
			return ErrInvalidFence
		}
	}
	return nil
}

// LoadFence validates and installs a signed fence snapshot. Every accepted
// generation is strictly newer than the currently installed one; rejected
// snapshots never touch the active fence or the accumulated counters.
func (g *DroneGeofenceFailsafeGate) LoadFence(snap FenceSnapshot) error {
	g.mu.Lock()
	defer g.mu.Unlock()

	if !validConfig(g.cfg) {
		return ErrInvalidConfig
	}
	if g.hasFence && snap.Generation <= g.fence.Generation {
		return ErrStaleFence
	}
	if snap.Signature != g.cfg.FenceSignature {
		return ErrBadFenceSignature
	}
	if err := validateFence(&snap); err != nil {
		return err
	}

	installed := snap
	installed.Zones = append([]Zone(nil), snap.Zones...)
	g.fence = installed
	g.hasFence = true
	g.needsRecheck = false
	g.stats.Fences++
	return nil
}

// SetPose rewrites the current position and velocity.
func (g *DroneGeofenceFailsafeGate) SetPose(pose FlightPose) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if !validPose(pose, g.cfg) {
		return ErrInvalidPose
	}
	g.pose = pose
	g.hasPose = true
	return nil
}

// SetLink records whether the remote control link is up. A down transition
// is counted as one link-loss event; a later up transition arms the fence
// recheck until a newer signed fence is loaded.
func (g *DroneGeofenceFailsafeGate) SetLink(up bool) error {
	g.mu.Lock()
	defer g.mu.Unlock()

	previous := g.linkUp
	g.linkUp = up
	switch {
	case previous && !up:
		g.stats.LinkLosses++
	case !previous && up:
		g.needsRecheck = true
	}
	return nil
}

func zoneRank(kind string) int {
	switch kind {
	case ZoneKindNoFly:
		return 3
	case ZoneKindLimit:
		return 2
	case ZoneKindAllow:
		return 1
	default:
		return 0
	}
}

func pointInCircle(x, y, centerX, centerY, radius float64) bool {
	dx := x - centerX
	dy := y - centerY
	radiusSquared := radius * radius
	tolerance := 1e-12 * math.Max(1, radiusSquared)
	return dx*dx+dy*dy <= radiusSquared+tolerance
}

func zoneActiveAt(zone Zone, now int64) bool {
	return zone.FromSec <= now && now <= zone.ToSec
}

func zoneWindowOverlapsHorizon(zone Zone, now int64, lookahead float64) bool {
	horizonEnd := float64(now) + math.Max(0, lookahead)
	return float64(zone.FromSec) <= horizonEnd && float64(zone.ToSec) >= float64(now)
}

// segmentCircleEntry returns the earliest parameter s in [0,1] at which the
// segment A->B first reaches the circle. A result of s==0 with ok==true means
// that A is already inside (or on) the circle. The continuous intersection
// test is what lets the gate detect a crossing while it is still seconds
// away instead of only at the boundary.
func segmentCircleEntry(ax, ay, bx, by, centerX, centerY, radius float64) (float64, bool) {
	dx := ax - centerX
	dy := ay - centerY
	ex := bx - ax
	ey := by - ay

	lengthSquared := ex*ex + ey*ey
	outsideSquared := dx*dx + dy*dy - radius*radius
	if outsideSquared <= 1e-12*math.Max(1, radius*radius) {
		return 0, true
	}
	if lengthSquared == 0 {
		return 0, false
	}

	projection := dx*ex + dy*ey
	discriminant := projection*projection - lengthSquared*outsideSquared
	scale := math.Max(1, projection*projection)
	if discriminant < 0 {
		if discriminant >= -1e-12*scale {
			discriminant = 0
		} else {
			return 0, false
		}
	}

	root := math.Sqrt(discriminant)
	entry := (-projection - root) / lengthSquared
	if entry < -1e-12 {
		return 0, false
	}
	if entry < 0 {
		entry = 0
	}
	if entry > 1+1e-12 {
		return 0, false
	}
	if entry > 1 {
		entry = 1
	}
	return entry, true
}

// classifyCurrent returns the most restrictive active zone containing the
// current pose. Overlapping zones resolve no-fly > limit > allow, with a
// stable ID tie-break for duplicate snapshots.
func classifyCurrent(zones []Zone, now int64, pose FlightPose) (Zone, bool) {
	var best Zone
	found := false
	bestRank := -1
	for _, zone := range zones {
		if !zoneActiveAt(zone, now) {
			continue
		}
		if !pointInCircle(pose.X, pose.Y, zone.CenterX, zone.CenterY, zone.RadiusM) {
			continue
		}
		rank := zoneRank(zone.Kind)
		if !found || rank > bestRank || (rank == bestRank && zone.ID < best.ID) {
			best = zone
			bestRank = rank
			found = true
		}
	}
	return best, found
}

func currentNoFly(zones []Zone, now int64, pose FlightPose) (Zone, bool) {
	for _, zone := range zones {
		if zone.Kind != ZoneKindNoFly || !zoneActiveAt(zone, now) {
			continue
		}
		if pointInCircle(pose.X, pose.Y, zone.CenterX, zone.CenterY, zone.RadiusM) {
			return zone, true
		}
	}
	return Zone{}, false
}

// currentAltitudeBreach returns the tightest altitude ceiling violated at
// the current pose by an active ceiling zone that contains the point.
func currentAltitudeBreach(zones []Zone, now int64, pose FlightPose) (Zone, float64, bool) {
	var best Zone
	ceiling := math.Inf(1)
	found := false
	for _, zone := range zones {
		if zone.Kind == ZoneKindNoFly || !zoneActiveAt(zone, now) {
			continue
		}
		if !pointInCircle(pose.X, pose.Y, zone.CenterX, zone.CenterY, zone.RadiusM) {
			continue
		}
		if pose.AltitudeM > zone.MaxAltitudeM && zone.MaxAltitudeM < ceiling {
			best = zone
			ceiling = zone.MaxAltitudeM
			found = true
		}
	}
	return best, ceiling, found
}

type predictedThreat struct {
	zone     Zone
	enterSec float64
	ceiling  float64
	noFly    bool
}

func threatMoreUrgent(candidate, current predictedThreat) bool {
	if candidate.enterSec != current.enterSec {
		return candidate.enterSec < current.enterSec
	}
	if candidate.noFly != current.noFly {
		return candidate.noFly
	}
	return candidate.zone.ID < current.zone.ID
}

// Evaluate predicts the next segment and returns the protection action.
// Every returned decision carries the fence generation it was derived from.
func (g *DroneGeofenceFailsafeGate) Evaluate() (FenceDecision, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	if !g.hasFence {
		return FenceDecision{}, ErrNoFence
	}
	g.stats.Decisions++
	generation := g.fence.Generation

	if g.landed {
		return FenceDecision{
			Action:     ActionLand,
			Generation: generation,
			AltitudeM:  g.pose.AltitudeM,
			Reason:     "aircraft-already-landed",
		}, nil
	}
	if g.needsRecheck {
		return FenceDecision{
			Action:     ActionRecheck,
			Generation: generation,
			AltitudeM:  g.pose.AltitudeM,
			Reason:     "link-restore-requires-fence-reload",
		}, nil
	}
	if g.now < g.fence.ValidFrom || g.now > g.fence.ValidTo {
		return g.evaluateExpiredLocked(generation), nil
	}
	if !g.linkUp {
		return g.evaluateLinkLossLocked(generation), nil
	}
	return g.evaluateNormalLocked(generation), nil
}

func (g *DroneGeofenceFailsafeGate) emit(action, zoneID string, generation int64, altitude float64, reason string) FenceDecision {
	decision := FenceDecision{
		Action:     action,
		ZoneID:     zoneID,
		Generation: generation,
		AltitudeM:  altitude,
		Reason:     reason,
	}
	switch action {
	case ActionDivert:
		g.stats.BorderAttempts++
		g.stats.Denied++
	case ActionDescend:
		g.stats.Denied++
	case ActionReturnHome:
		g.stats.Returns++
		g.stats.Denied++
	case ActionLand:
		if !g.landed {
			g.landed = true
			g.stats.Landings++
		}
		g.stats.Denied++
	}
	return decision
}

// evaluateExpiredLocked implements the degraded mode for a fence whose own
// validity window has elapsed: only the footprint of an allowed zone keeps
// the aircraft on hold; every other position is an immediate landing.
func (g *DroneGeofenceFailsafeGate) evaluateExpiredLocked(generation int64) FenceDecision {
	zone, ok := classifyCurrent(g.fence.Zones, g.now, g.pose)
	if ok && zone.Kind == ZoneKindAllow {
		return g.emit(ActionHold, zone.ID, generation, g.pose.AltitudeM, "fence-expired")
	}
	zoneID := ""
	if ok {
		zoneID = zone.ID
	}
	return g.emit(ActionLand, zoneID, generation, g.pose.AltitudeM, "fence-expired-not-covered-by-allow-zone")
}

// evaluateLinkLossLocked resolves the link-loss failsafe hierarchy. A no-fly
// zone occupied now or crossed by the straight home segment forces an
// immediate landing (never a straight return through the restriction); an
// altitude ceiling breach commands a descent; otherwise the aircraft returns
// home until the cumulative return/link-loss budgets are exhausted.
func (g *DroneGeofenceFailsafeGate) evaluateLinkLossLocked(generation int64) FenceDecision {
	pose := g.pose

	if zone, ok := currentNoFly(g.fence.Zones, g.now, pose); ok {
		return g.emit(ActionLand, zone.ID, generation, pose.AltitudeM, "link-loss-inside-no-fly-zone")
	}

	// The straight return segment is part of the failsafe route. A no-fly
	// crossing on that route is a hard stop: descending cannot clear an XY
	// exclusion, and the no-fly encounter is also the most urgent threat.
	for _, zone := range g.fence.Zones {
		if zone.Kind != ZoneKindNoFly || !zoneActiveAt(zone, g.now) {
			continue
		}
		_, crosses := segmentCircleEntry(pose.X, pose.Y, g.cfg.HomeX, g.cfg.HomeY,
			zone.CenterX, zone.CenterY, zone.RadiusM)
		if !crosses {
			continue
		}
		return g.emit(ActionLand, zone.ID, generation, pose.AltitudeM, "return-home-path-crosses-no-fly-zone")
	}

	if zone, ceiling, ok := currentAltitudeBreach(g.fence.Zones, g.now, pose); ok {
		return g.emit(ActionDescend, zone.ID, generation, ceiling, "link-loss-altitude-ceiling-breach")
	}

	for _, zone := range g.fence.Zones {
		if zone.Kind == ZoneKindNoFly || !zoneActiveAt(zone, g.now) {
			continue
		}
		if pose.AltitudeM <= zone.MaxAltitudeM {
			continue
		}
		_, crosses := segmentCircleEntry(pose.X, pose.Y, g.cfg.HomeX, g.cfg.HomeY,
			zone.CenterX, zone.CenterY, zone.RadiusM)
		if crosses {
			return g.emit(ActionDescend, zone.ID, generation, zone.MaxAltitudeM, "return-home-path-altitude-ceiling")
		}
	}

	if g.stats.Returns >= g.cfg.MaxReturns || g.stats.LinkLosses >= g.cfg.MaxLinkLosses {
		return g.emit(ActionLand, "", generation, pose.AltitudeM, "failsafe-budget-exhausted")
	}
	return g.emit(ActionReturnHome, "", generation, pose.AltitudeM, "link-loss-return-home")
}

// evaluateNormalLocked predicts the straight segment over the configured
// lookahead and selects the most urgent threat. Current incursions are acted
// on immediately; predicted no-fly crossings request a divert subject to the
// border-attempt budget; predicted ceiling breaches request a descent.
func (g *DroneGeofenceFailsafeGate) evaluateNormalLocked(generation int64) FenceDecision {
	pose := g.pose

	if zone, ok := currentNoFly(g.fence.Zones, g.now, pose); ok {
		return g.emit(ActionLand, zone.ID, generation, pose.AltitudeM, "inside-no-fly-zone")
	}
	if zone, ceiling, ok := currentAltitudeBreach(g.fence.Zones, g.now, pose); ok {
		return g.emit(ActionDescend, zone.ID, generation, ceiling, "current-altitude-ceiling-breach")
	}

	horizon := math.Max(0, g.cfg.LookaheadSeconds)
	predictedX := pose.X + pose.VelocityX*horizon
	predictedY := pose.Y + pose.VelocityY*horizon

	var urgent predictedThreat
	haveUrgent := false
	for i := range g.fence.Zones {
		zone := g.fence.Zones[i]
		if !zoneWindowOverlapsHorizon(zone, g.now, horizon) {
			continue
		}
		entry, hit := segmentCircleEntry(pose.X, pose.Y, predictedX, predictedY,
			zone.CenterX, zone.CenterY, zone.RadiusM)
		if !hit {
			continue
		}
		enterSec := entry * horizon
		if zone.Kind == ZoneKindNoFly {
			candidate := predictedThreat{zone: zone, enterSec: enterSec, noFly: true}
			if !haveUrgent || threatMoreUrgent(candidate, urgent) {
				urgent = candidate
				haveUrgent = true
			}
			continue
		}
		if pose.AltitudeM <= zone.MaxAltitudeM {
			continue
		}
		candidate := predictedThreat{zone: zone, enterSec: enterSec, ceiling: zone.MaxAltitudeM}
		if !haveUrgent || threatMoreUrgent(candidate, urgent) {
			urgent = candidate
			haveUrgent = true
		}
	}

	if !haveUrgent {
		return g.emit(ActionHold, "", generation, pose.AltitudeM, "within-safe-envelope")
	}
	if urgent.noFly {
		if g.stats.BorderAttempts >= g.cfg.MaxBorderAttempts {
			return g.emit(ActionLand, urgent.zone.ID, generation, pose.AltitudeM, "border-attempt-budget-exhausted")
		}
		return g.emit(ActionDivert, urgent.zone.ID, generation, pose.AltitudeM, "predicted-no-fly-crossing")
	}
	return g.emit(ActionDescend, urgent.zone.ID, generation, urgent.ceiling, "predicted-altitude-ceiling")
}

// State returns the flight and protection state.
func (g *DroneGeofenceFailsafeGate) State() FlightStateView {
	g.mu.Lock()
	defer g.mu.Unlock()

	view := FlightStateView{
		Pose:           g.pose,
		LinkUp:         g.linkUp,
		BorderAttempts: g.stats.BorderAttempts,
		LinkLosses:     g.stats.LinkLosses,
		Returns:        g.stats.Returns,
		Landed:         g.landed,
		NeedsRecheck:   g.needsRecheck,
	}
	if g.hasFence {
		view.Generation = g.fence.Generation
		view.FenceValid = g.now >= g.fence.ValidFrom && g.now <= g.fence.ValidTo
		if zone, ok := classifyCurrent(g.fence.Zones, g.now, g.pose); ok {
			view.ZoneID = zone.ID
			view.ZoneKind = zone.Kind
		}
	}
	return view
}

// Generation returns the generation of the loaded fence.
func (g *DroneGeofenceFailsafeGate) Generation() int64 {
	g.mu.Lock()
	defer g.mu.Unlock()
	if !g.hasFence {
		return 0
	}
	return g.fence.Generation
}

// Stats reports the accumulated counters.
func (g *DroneGeofenceFailsafeGate) Stats() FenceStats {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.stats
}

// Snapshot exports the fence, pose, link state and counters.
func (g *DroneGeofenceFailsafeGate) Snapshot() ([]byte, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	envelope := gateSnapshot{
		Version:      gateSnapshotVersion,
		Now:          g.now,
		Config:       g.cfg,
		HasFence:     g.hasFence,
		Fence:        g.fence,
		HasPose:      g.hasPose,
		Pose:         g.pose,
		LinkUp:       g.linkUp,
		NeedsRecheck: g.needsRecheck,
		Landed:       g.landed,
		Stats:        g.stats,
	}
	return json.Marshal(&envelope)
}

func ensureJSONEOF(decoder *json.Decoder) error {
	var extra any
	if err := decoder.Decode(&extra); err == io.EOF {
		return nil
	} else if err != nil {
		return err
	}
	return errors.New("trailing snapshot data")
}

func validateSnapshotEnvelope(envelope *gateSnapshot) error {
	stats := envelope.Stats
	if stats.Fences < 0 || stats.Decisions < 0 || stats.BorderAttempts < 0 ||
		stats.LinkLosses < 0 || stats.Returns < 0 || stats.Landings < 0 || stats.Denied < 0 {
		return ErrBadSnapshot
	}
	pose := envelope.Pose
	if !finiteValue(pose.X) || !finiteValue(pose.Y) || !finiteValue(pose.AltitudeM) ||
		!finiteValue(pose.VelocityX) || !finiteValue(pose.VelocityY) {
		return ErrBadSnapshot
	}
	if envelope.HasFence {
		if err := validateFence(&envelope.Fence); err != nil {
			return ErrBadSnapshot
		}
	}
	return nil
}

// Restore replaces the whole gate state from a snapshot. The payload is fully
// decoded and validated before the live state is touched, so a rejected
// restore leaves the running gate unchanged.
func (g *DroneGeofenceFailsafeGate) Restore(data []byte) error {
	if len(data) == 0 {
		return ErrBadSnapshot
	}

	var envelope gateSnapshot
	decoder := json.NewDecoder(bytes.NewReader(data))
	if err := decoder.Decode(&envelope); err != nil {
		return ErrBadSnapshot
	}
	if err := ensureJSONEOF(decoder); err != nil {
		return ErrBadSnapshot
	}
	if envelope.Version != gateSnapshotVersion {
		return ErrBadSnapshot
	}
	if err := validateSnapshotEnvelope(&envelope); err != nil {
		return ErrBadSnapshot
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	g.now = envelope.Now
	g.hasFence = envelope.HasFence
	g.fence = envelope.Fence
	if g.fence.Zones != nil {
		g.fence.Zones = append([]Zone(nil), envelope.Fence.Zones...)
	}
	g.hasPose = envelope.HasPose
	g.pose = envelope.Pose
	g.linkUp = envelope.LinkUp
	g.needsRecheck = envelope.NeedsRecheck
	g.landed = envelope.Landed
	g.stats = envelope.Stats
	return nil
}
