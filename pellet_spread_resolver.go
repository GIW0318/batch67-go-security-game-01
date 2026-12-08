package task

import (
	"errors"
	"sync"
)

var errNotImplemented = errors.New("not implemented")

// Errors reported while registering targets, resolving shots and moving
// snapshots between resolvers.
var (
	ErrInvalidRequest  = errors.New("invalid request")
	ErrFrameRegression = errors.New("frame regression")
	ErrDuplicateTarget = errors.New("duplicate target")
	ErrUnknownTarget   = errors.New("unknown target")
	ErrBadSnapshot     = errors.New("bad spread snapshot")
)

// PelletTarget is one registered target for pellet sweeps.
type PelletTarget struct {
	ID           string
	AngleDeg     int
	HalfAngleDeg int
	Distance     int
}

// SpreadConfig carries the pellet count, range and damage bounds of one
// resolver.
type SpreadConfig struct {
	MaxPellets  int
	MaxRange    int
	ConeDegrees int
	NearRange   int
	MidRange    int
	NearDamage  int
	MidDamage   int
	FarDamage   int
	PelletFloor int
	TargetCap   int
}

// FireRequest is one shot submission at one logical frame.
type FireRequest struct {
	Frame       int
	WeaponID    string
	ShotSeq     int
	PelletCount int
}

// PelletHit reports one resolved pellet.
type PelletHit struct {
	PelletIndex int
	AngleDeg    int
	TargetID    string
	Distance    int
	Damage      int
	Discarded   bool
}

// TargetTotal reports the capped damage one shot dealt to one target.
type TargetTotal struct {
	TargetID string
	Damage   int
	Capped   bool
}

// FireResult reports one settled shot.
type FireResult struct {
	Frame     int
	WeaponID  string
	ShotSeq   int
	Pellets   []PelletHit
	Totals    []TargetTotal
	Discarded int
	Capped    bool
}

// SpreadStats reports cumulative counters plus the current shot values.
type SpreadStats struct {
	Shots       int
	Pellets     int
	Hits        int
	Discarded   int
	CappedShots int
	Frame       int
	Settled     int
}

// PelletSpreadResolver owns deterministic pellet spread, sweep resolution and
// per-shot target caps.
type PelletSpreadResolver struct {
	mu sync.Mutex

	cfg   SpreadConfig
	frame int

	targets map[string]PelletTarget
	shots   map[string]FireResult
	order   []string

	lastShot FireResult
	hasLast  bool

	shootCount  int
	pelletCount int
	hitCount    int
	dropCount   int
	cappedShots int
}

// NewPelletSpreadResolver builds a resolver with the given bounds.
func NewPelletSpreadResolver(cfg SpreadConfig) *PelletSpreadResolver {
	return &PelletSpreadResolver{cfg: cfg}
}

// Config returns the bounds the resolver was built with.
func (r *PelletSpreadResolver) Config() SpreadConfig {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.cfg
}

// Frame returns the current logical frame.
func (r *PelletSpreadResolver) Frame() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.frame
}

// RegisterTarget adds one target to the sweep table.
func (r *PelletSpreadResolver) RegisterTarget(spec PelletTarget) error {
	return errNotImplemented
}

// RemoveTarget deletes one target from the sweep table.
func (r *PelletSpreadResolver) RemoveTarget(id string) error {
	return errNotImplemented
}

// Targets returns all registered targets ordered by identifier.
func (r *PelletSpreadResolver) Targets() []PelletTarget {
	return nil
}

// Fire resolves one shot and settles its pellets.
func (r *PelletSpreadResolver) Fire(req FireRequest) (FireResult, error) {
	return FireResult{}, errNotImplemented
}

// ShotResult returns the settled result of one weapon and shot sequence.
func (r *PelletSpreadResolver) ShotResult(weaponID string, shotSeq int) (FireResult, bool) {
	return FireResult{}, false
}

// LastShot returns the most recently settled shot.
func (r *PelletSpreadResolver) LastShot() (FireResult, bool) {
	return FireResult{}, false
}

// SettledShots returns how many distinct shots have been settled.
func (r *PelletSpreadResolver) SettledShots() int {
	return 0
}

// Snapshot exports the full resolver state.
func (r *PelletSpreadResolver) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the full resolver state from a snapshot.
func (r *PelletSpreadResolver) Restore(data []byte) error {
	return errNotImplemented
}

// Stats reports cumulative counters plus current shot values.
func (r *PelletSpreadResolver) Stats() SpreadStats {
	return SpreadStats{}
}
