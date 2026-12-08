package task

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"hash/fnv"
	"math/rand"
	"sort"
	"strconv"
	"sync"
)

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

type spreadSnapshot struct {
	Config      SpreadConfig   `json:"config"`
	Frame       int            `json:"frame"`
	Targets     []PelletTarget `json:"targets"`
	Shots       []FireResult   `json:"shots"`
	ShootCount  int            `json:"shoot_count"`
	PelletCount int            `json:"pellet_count"`
	HitCount    int            `json:"hit_count"`
	DropCount   int            `json:"drop_count"`
	CappedShots int            `json:"capped_shots"`
}

// PelletSpreadResolver owns deterministic pellet spread, sweep resolution and
// per-shot target caps.
type PelletSpreadResolver struct {
	mu sync.Mutex

	cfg   SpreadConfig
	frame int

	targets map[string]PelletTarget
	order   []string

	shots map[string]FireResult
	seq   []string

	shootCount  int
	pelletCount int
	hitCount    int
	dropCount   int
	cappedShots int
}

// NewPelletSpreadResolver builds a resolver with the given bounds.
func NewPelletSpreadResolver(cfg SpreadConfig) *PelletSpreadResolver {
	return &PelletSpreadResolver{
		cfg:     cfg,
		targets: make(map[string]PelletTarget),
		shots:   make(map[string]FireResult),
	}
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
	if spec.ID == "" || spec.Distance < 0 || spec.HalfAngleDeg < 0 {
		return ErrInvalidRequest
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	if _, exists := r.targets[spec.ID]; exists {
		return ErrDuplicateTarget
	}
	r.targets[spec.ID] = spec
	r.order = append(r.order, spec.ID)
	return nil
}

// RemoveTarget deletes one target from the sweep table.
func (r *PelletSpreadResolver) RemoveTarget(id string) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	if _, exists := r.targets[id]; !exists {
		return ErrUnknownTarget
	}
	delete(r.targets, id)
	for i, targetID := range r.order {
		if targetID == id {
			r.order = append(r.order[:i], r.order[i+1:]...)
			break
		}
	}
	return nil
}

// Targets returns all registered targets ordered by identifier.
func (r *PelletSpreadResolver) Targets() []PelletTarget {
	r.mu.Lock()
	defer r.mu.Unlock()

	targets := make([]PelletTarget, 0, len(r.targets))
	for _, target := range r.targets {
		targets = append(targets, target)
	}
	sort.Slice(targets, func(i, j int) bool {
		return targets[i].ID < targets[j].ID
	})
	return targets
}

func shotKey(weaponID string, shotSeq int) string {
	return weaponID + "#" + strconv.Itoa(shotSeq)
}

// spreadSeed derives a stable seed from the shot identity so the same
// sequence always reproduces the same pellet distribution, even after a
// snapshot restore, without sharing mutable random state across goroutines.
func spreadSeed(weaponID string, shotSeq, pelletCount int) int64 {
	hasher := fnv.New64a()
	hasher.Write([]byte(weaponID))
	var scratch [8]byte
	binary.LittleEndian.PutUint64(scratch[:], uint64(shotSeq))
	hasher.Write(scratch[:])
	binary.LittleEndian.PutUint64(scratch[:], uint64(pelletCount))
	hasher.Write(scratch[:])
	return int64(hasher.Sum64())
}

// Fire resolves one shot and settles its pellets.
func (r *PelletSpreadResolver) Fire(req FireRequest) (FireResult, error) {
	if req.WeaponID == "" || req.ShotSeq < 0 || req.PelletCount <= 0 || req.PelletCount > r.cfg.MaxPellets || req.Frame < 0 {
		return FireResult{}, ErrInvalidRequest
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	// Idempotent resubmits always replay the first distribution, regardless
	// of the frame they arrive on, so they never hit frame regression.
	key := shotKey(req.WeaponID, req.ShotSeq)
	if settled, exists := r.shots[key]; exists {
		return settled, nil
	}

	if req.Frame < r.frame {
		return FireResult{}, ErrFrameRegression
	}

	r.frame = req.Frame
	result := r.settleLocked(req)

	r.shots[key] = result
	r.seq = append(r.seq, key)

	r.shootCount++
	r.pelletCount += len(result.Pellets)
	r.dropCount += result.Discarded
	if result.Capped {
		r.cappedShots++
	}
	for _, pellet := range result.Pellets {
		if !pellet.Discarded {
			r.hitCount++
		}
	}
	return result, nil
}

func (r *PelletSpreadResolver) settleLocked(req FireRequest) FireResult {
	result := FireResult{
		Frame:    req.Frame,
		WeaponID: req.WeaponID,
		ShotSeq:  req.ShotSeq,
		Pellets:  make([]PelletHit, 0, req.PelletCount),
		Totals:   []TargetTotal{},
	}

	rng := rand.New(rand.NewSource(spreadSeed(req.WeaponID, req.ShotSeq, req.PelletCount)))
	span := r.cfg.ConeDegrees * 2
	rawByTarget := make(map[string]int)
	var hitOrder []string

	for index := 0; index < req.PelletCount; index++ {
		angle := rng.Intn(span + 1)
		if span > 0 {
			angle -= r.cfg.ConeDegrees
		}

		pellet := PelletHit{PelletIndex: index, AngleDeg: angle}
		target, matched := r.sweepTargetLocked(angle)
		if !matched || target.Distance > r.cfg.MaxRange {
			pellet.Discarded = true
			result.Discarded++
			result.Pellets = append(result.Pellets, pellet)
			continue
		}

		pellet.TargetID = target.ID
		pellet.Distance = target.Distance
		pellet.Damage = r.damageForDistance(target.Distance)
		result.Pellets = append(result.Pellets, pellet)

		if _, seen := rawByTarget[target.ID]; !seen {
			hitOrder = append(hitOrder, target.ID)
		}
		rawByTarget[target.ID] += pellet.Damage
	}

	sort.Strings(hitOrder)
	for _, targetID := range hitOrder {
		rawDamage := rawByTarget[targetID]
		total := TargetTotal{TargetID: targetID, Damage: rawDamage}
		if rawDamage > r.cfg.TargetCap {
			overflow := rawDamage - r.cfg.TargetCap
			total.Damage = r.cfg.TargetCap
			total.Capped = true
			result.Capped = true
			result.Discarded += overflow
		}
		result.Totals = append(result.Totals, total)
	}
	return result
}

// sweepTargetLocked picks the nearest registered target whose angular window
// contains the pellet angle.
func (r *PelletSpreadResolver) sweepTargetLocked(angle int) (PelletTarget, bool) {
	var nearest PelletTarget
	matched := false
	for _, id := range r.order {
		target := r.targets[id]
		delta := angle - target.AngleDeg
		if delta < 0 {
			delta = -delta
		}
		if delta > target.HalfAngleDeg {
			continue
		}
		if !matched || target.Distance < nearest.Distance ||
			(target.Distance == nearest.Distance && target.ID < nearest.ID) {
			nearest = target
			matched = true
		}
	}
	return nearest, matched
}

// damageForDistance applies the constant near/mid damage bands and a linear
// far-band decay from MidDamage at MidRange down to FarDamage at MaxRange.
// Damage that decays below the configured pellet floor rounds down to zero.
func (r *PelletSpreadResolver) damageForDistance(distance int) int {
	cfg := r.cfg
	switch {
	case distance <= cfg.NearRange:
		return cfg.NearDamage
	case distance <= cfg.MidRange:
		return cfg.MidDamage
	default:
		damage := cfg.FarDamage
		if span := cfg.MaxRange - cfg.MidRange; span > 0 {
			damage = cfg.FarDamage +
				(cfg.MidDamage-cfg.FarDamage)*(cfg.MaxRange-distance)/span
		}
		if damage < cfg.PelletFloor {
			return 0
		}
		return damage
	}
}

// ShotResult returns the settled result of one weapon and shot sequence.
func (r *PelletSpreadResolver) ShotResult(weaponID string, shotSeq int) (FireResult, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	result, ok := r.shots[shotKey(weaponID, shotSeq)]
	return result, ok
}

// LastShot returns the most recently settled shot.
func (r *PelletSpreadResolver) LastShot() (FireResult, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.seq) == 0 {
		return FireResult{}, false
	}
	return r.shots[r.seq[len(r.seq)-1]], true
}

// SettledShots returns how many distinct shots have been settled.
func (r *PelletSpreadResolver) SettledShots() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.shots)
}

// Snapshot exports the full resolver state.
func (r *PelletSpreadResolver) Snapshot() ([]byte, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	snap := spreadSnapshot{
		Config:      r.cfg,
		Frame:       r.frame,
		Targets:     make([]PelletTarget, 0, len(r.order)),
		Shots:       make([]FireResult, 0, len(r.seq)),
		ShootCount:  r.shootCount,
		PelletCount: r.pelletCount,
		HitCount:    r.hitCount,
		DropCount:   r.dropCount,
		CappedShots: r.cappedShots,
	}
	for _, id := range r.order {
		snap.Targets = append(snap.Targets, r.targets[id])
	}
	for _, key := range r.seq {
		snap.Shots = append(snap.Shots, r.shots[key])
	}
	return json.Marshal(snap)
}

// Restore replaces the full resolver state from a snapshot.
func (r *PelletSpreadResolver) Restore(data []byte) error {
	if len(data) == 0 {
		return ErrBadSnapshot
	}
	var snap spreadSnapshot
	if err := json.Unmarshal(data, &snap); err != nil {
		return ErrBadSnapshot
	}

	targets := make(map[string]PelletTarget, len(snap.Targets))
	order := make([]string, 0, len(snap.Targets))
	for _, target := range snap.Targets {
		if target.ID == "" {
			return ErrBadSnapshot
		}
		if _, exists := targets[target.ID]; exists {
			return ErrBadSnapshot
		}
		targets[target.ID] = target
		order = append(order, target.ID)
	}

	shots := make(map[string]FireResult, len(snap.Shots))
	seq := make([]string, 0, len(snap.Shots))
	for _, shot := range snap.Shots {
		if shot.WeaponID == "" {
			return ErrBadSnapshot
		}
		key := shotKey(shot.WeaponID, shot.ShotSeq)
		if _, exists := shots[key]; exists {
			return ErrBadSnapshot
		}
		shots[key] = shot
		seq = append(seq, key)
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	r.cfg = snap.Config
	r.frame = snap.Frame
	r.targets = targets
	r.order = order
	r.shots = shots
	r.seq = seq
	r.shootCount = snap.ShootCount
	r.pelletCount = snap.PelletCount
	r.hitCount = snap.HitCount
	r.dropCount = snap.DropCount
	r.cappedShots = snap.CappedShots
	return nil
}

// Stats reports cumulative counters plus current shot values.
func (r *PelletSpreadResolver) Stats() SpreadStats {
	r.mu.Lock()
	defer r.mu.Unlock()
	return SpreadStats{
		Shots:       r.shootCount,
		Pellets:     r.pelletCount,
		Hits:        r.hitCount,
		Discarded:   r.dropCount,
		CappedShots: r.cappedShots,
		Frame:       r.frame,
		Settled:     len(r.shots),
	}
}
