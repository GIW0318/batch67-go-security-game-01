package task

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"sync"
)

// Errors reported by the weapon heat board.
var (
	ErrInvalidArgument = errors.New("invalid argument")
	ErrWeaponUnknown   = errors.New("weapon is not registered")
	ErrWeaponExists    = errors.New("weapon is already registered")
	ErrWeaponLimit     = errors.New("weapon capacity reached")
	ErrShotUnknown     = errors.New("shot is not recorded")
	ErrShotExists      = errors.New("shot sequence already recorded")
	ErrShotVoided      = errors.New("shot is already voided")
	ErrShotLimit       = errors.New("shot capacity reached")
	ErrOverheated      = errors.New("weapon is locked by overheat")
	ErrSinkMissing     = errors.New("heat sink is not fitted")
	ErrBadSnapshot     = errors.New("malformed snapshot")
	ErrInvariant       = errors.New("board invariant violated")
)

// Heat bands kept by the board.
const (
	HeatCold = "cold"
	HeatWarm = "warm"
	HeatHot  = "hot"
)

// HeatConfig bounds one weapon heat board. MaxHeat is the fleet wide ceiling
// that further narrows the individual cap of every weapon; SafeHeat is the
// heat at or below which an overheated weapon unlocks; the three rates are the
// heat removed per tick in the cold, warm and hot bands.
type HeatConfig struct {
	MaxWeapons  int
	MaxShots    int
	MaxHeat     int
	SafeHeat    int
	ColdRate    int
	WarmRate    int
	HotRate     int
	SweepBudget int
}

// WeaponView reports the visible heat picture of one weapon. MaxHeat is the
// effective ceiling, which is the smaller of the registered cap and the fleet
// ceiling.
type WeaponView struct {
	WeaponID   string
	MaxHeat    int
	Heat       int
	Band       string
	Overheated bool
	Shots      int
	Voided     int
	Sink       bool
	Revision   uint64
}

// ShotView reports one recorded shot.
type ShotView struct {
	WeaponID string
	ShotID   string
	Heat     int
	Voided   bool
	Revision uint64
}

// BandView reports the band one weapon currently sits in.
type BandView struct {
	WeaponID   string
	MaxHeat    int
	Heat       int
	Band       string
	Overheated bool
}

// CoolReport is the outcome of one accepted cooling pass.
type CoolReport struct {
	WeaponID string
	Ticks    int
	Before   int
	After    int
	Removed  int
	Band     string
	Revision uint64
}

// SweepReport is the outcome of one bounded cooling sweep.
type SweepReport struct {
	Examined   int // weapons inspected in this pass
	Cooled     int // weapons that lost heat in this pass
	Remaining  int // weapons the pass did not reach
	BudgetLeft int // weapons the pass was allowed to inspect but did not
}

// HeatStats counts the activity of one weapon heat board.
type HeatStats struct {
	Weapons    int
	Overheated int
	Shots      int
	Voided     int
	Fired      int64
	Voids      int64
	Cooling    int64 // heat removed by accepted cooling
	Unlocks    int64
	SinkStrips int64
	Sweeps     int64
	Rejected   int64
	Revision   uint64
}

// heatShotState is one recorded shot.
type heatShotState struct {
	view ShotView
}

// heatWeaponState is one registered weapon plus its shot ledger. The heat is
// never stored as an independent fact: it is derived as liveShotSum minus
// dissipated, clamped at zero. liveSum and voidedCount are cached projections
// of the shot ledger and are cross-checked by Validate.
type heatWeaponState struct {
	id          string
	maxHeat     int // registered cap, before the fleet ceiling is applied
	sink        bool
	overheated  bool
	dissipated  int // heat carried away so far
	liveSum     int // cached sum of heat of non-voided shots
	liveShots   int // cached number of non-voided shots
	voidedCount int
	rev         uint64 // per-weapon revision, advanced by touches to this weapon
	shots       map[string]*heatShotState
	shotOrder   []string // recording order, used by snapshots
}

// WeaponHeatBoard arbitrates weapon caps, the shot ledger every heat value is
// derived from, overheat locking, the band index and the bounded cooling
// sweep.
type WeaponHeatBoard struct {
	cfg HeatConfig

	mu         sync.Mutex
	revision   uint64 // board wide revision
	weapons    map[string]*heatWeaponState
	sweepOrder []string // registration (oldest first) order used by Sweep
	sweepAt    int      // next index in sweepOrder to inspect
	stats      HeatStats
}

const (
	snapshotMagic   = "gsb-weapon-heat-board"
	snapshotVersion = 1
)

// snapshotDTO is the opaque, versioned persistence form of the board.
type snapshotDTO struct {
	Magic      string          `json:"magic"`
	Version    int             `json:"version"`
	Revision   uint64          `json:"revision"`
	Config     HeatConfig      `json:"config"`
	Stats      HeatStats       `json:"stats"`
	SweepAt    int             `json:"sweep_at"`
	SweepOrder []string        `json:"sweep_order"`
	Weapons    []weaponSnapDTO `json:"weapons"`
}

type weaponSnapDTO struct {
	ID         string        `json:"id"`
	MaxHeat    int           `json:"max_heat"`
	Sink       bool          `json:"sink"`
	Overheated bool          `json:"overheated"`
	Dissipated int           `json:"dissipated"`
	Revision   uint64        `json:"revision"`
	Shots      []shotSnapDTO `json:"shots"`
}

type shotSnapDTO struct {
	ShotID   string `json:"shot_id"`
	Heat     int    `json:"heat"`
	Voided   bool   `json:"voided"`
	Revision uint64 `json:"revision"`
}

// NewWeaponHeatBoard builds a usable, empty board with the given bounds. The
// board starts at revision 0.
func NewWeaponHeatBoard(cfg HeatConfig) *WeaponHeatBoard {
	return &WeaponHeatBoard{
		cfg:     cfg,
		weapons: make(map[string]*heatWeaponState),
	}
}

func validateHeatConfig(cfg HeatConfig) error {
	if cfg.MaxWeapons <= 0 || cfg.MaxShots <= 0 || cfg.MaxHeat <= 0 {
		return ErrInvalidArgument
	}
	if cfg.SafeHeat < 0 || cfg.SafeHeat >= cfg.MaxHeat {
		return ErrInvalidArgument
	}
	if cfg.ColdRate <= 0 || cfg.WarmRate <= 0 || cfg.HotRate <= 0 || cfg.SweepBudget <= 0 {
		return ErrInvalidArgument
	}
	return nil
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// effectiveMaxLocked is the ceiling that actually applies to one weapon: the
// smaller of its registered cap and the fleet wide ceiling.
func effectiveMaxLocked(w *heatWeaponState, cfg HeatConfig) int {
	return minInt(w.maxHeat, cfg.MaxHeat)
}

// heatLocked derives the current heat from the live shot ledger and the heat
// already carried away, never going below zero.
func heatLocked(w *heatWeaponState) int {
	heat := w.liveSum - w.dissipated
	if heat < 0 {
		return 0
	}
	return heat
}

// bandForHeat classifies heat against the effective ceiling using quarter
// boundaries of the floor-rounded percentage: cold below 25%, hot at or above
// 75%, warm in between. The boundary sides are part of the contract: heat at
// exactly 75% is hot and heat at 25% is warm.
func bandForHeat(heat, maxHeat int) string {
	ratio := heat * 100 / maxHeat
	switch {
	case ratio < 25:
		return HeatCold
	case ratio < 75:
		return HeatWarm
	default:
		return HeatHot
	}
}

func rateForBand(cfg HeatConfig, band string) int {
	switch band {
	case HeatCold:
		return cfg.ColdRate
	case HeatWarm:
		return cfg.WarmRate
	default:
		return cfg.HotRate
	}
}

// unlockIfSafeLocked releases a latched overheat lock once heat is at or below
// the configured safe line. It reports whether an unlock happened and counts
// the event.
func (b *WeaponHeatBoard) unlockIfSafeLocked(w *heatWeaponState) bool {
	heat := heatLocked(w)
	maxHeat := effectiveMaxLocked(w, b.cfg)
	// The safe line is normally below the effective ceiling; the extra
	// ceiling guard keeps the latch coherent for any accepted bounds.
	if w.overheated && heat <= b.cfg.SafeHeat && heat < maxHeat {
		w.overheated = false
		b.stats.Unlocks++
		return true
	}
	return false
}

// reconcileLockLocked applies the ceiling and safe line against the current
// derived heat, used after a configuration change or a restore merge. A lock
// is latched at the ceiling and only released at the safe line, so the
// hysteresis window stays meaningful.
func (b *WeaponHeatBoard) reconcileLockLocked(w *heatWeaponState) {
	heat := heatLocked(w)
	if heat >= effectiveMaxLocked(w, b.cfg) {
		w.overheated = true
	}
	b.unlockIfSafeLocked(w)
}

func (w *heatWeaponState) viewLocked(cfg HeatConfig) WeaponView {
	heat := heatLocked(w)
	maxHeat := effectiveMaxLocked(w, cfg)
	return WeaponView{
		WeaponID:   w.id,
		MaxHeat:    maxHeat,
		Heat:       heat,
		Band:       bandForHeat(heat, maxHeat),
		Overheated: w.overheated,
		Shots:      len(w.shots),
		Voided:     w.voidedCount,
		Sink:       w.sink,
		Revision:   w.rev,
	}
}

// statsLocked builds the observable stats. Every gauge and every ledger
// derived counter is recomputed from the same weapon/shot facts; only the
// non-derivable event counters (unlocks, sink strips, sweeps, rejections) are
// accumulated.
func (b *WeaponHeatBoard) statsLocked() HeatStats {
	stats := b.stats
	stats.Weapons = len(b.weapons)
	stats.Overheated = 0
	stats.Shots = 0
	stats.Voided = 0
	stats.Cooling = 0
	for _, w := range b.weapons {
		stats.Shots += len(w.shots)
		stats.Voided += w.voidedCount
		stats.Cooling += int64(w.dissipated)
		if w.overheated {
			stats.Overheated++
		}
	}
	stats.Fired = int64(stats.Shots)
	stats.Voids = int64(stats.Voided)
	stats.Revision = b.revision
	return stats
}

// Config returns the bounds the board was built with.
func (b *WeaponHeatBoard) Config() (HeatConfig, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.cfg, nil
}

// Configure replaces the bounds without touching weapons, shots or already
// carried away heat. Every bound must be positive and SafeHeat must be
// smaller than MaxHeat. A successful configuration advances the revision. The
// new fleet ceiling applies at once: a weapon whose heat already reaches the
// narrowed ceiling is locked by overheat and further shots are rejected until
// it cools to the safe line. Existing weapons, shots and void records are
// preserved even when a new bound is smaller than the current population.
func (b *WeaponHeatBoard) Configure(cfg HeatConfig) error {
	if err := validateHeatConfig(cfg); err != nil {
		return err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.cfg = cfg
	b.revision++
	for _, w := range b.weapons {
		b.reconcileLockLocked(w)
	}
	return nil
}

// Revision reports the current revision of the board.
func (b *WeaponHeatBoard) Revision() (uint64, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.revision, nil
}

// Stats returns the counters of the board.
func (b *WeaponHeatBoard) Stats() (HeatStats, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.statsLocked(), nil
}

// AddWeapon registers one weapon with its own heat cap and whether a heat
// sink is fitted. The identifier must not be empty, the cap must be positive,
// the identifier must be unused and the board must stay within MaxWeapons.
// The weapon starts cold, without shots and unlocked. An accepted
// registration advances the revision.
func (b *WeaponHeatBoard) AddWeapon(weaponID string, maxHeat int, sink bool) (WeaponView, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if weaponID == "" || maxHeat <= 0 {
		b.stats.Rejected++
		return WeaponView{}, ErrInvalidArgument
	}
	if _, exists := b.weapons[weaponID]; exists {
		b.stats.Rejected++
		return WeaponView{}, ErrWeaponExists
	}
	if len(b.weapons) >= b.cfg.MaxWeapons {
		b.stats.Rejected++
		return WeaponView{}, ErrWeaponLimit
	}
	w := &heatWeaponState{
		id:      weaponID,
		maxHeat: maxHeat,
		sink:    sink,
		rev:     1,
		shots:   make(map[string]*heatShotState),
	}
	b.weapons[weaponID] = w
	b.sweepOrder = append(b.sweepOrder, weaponID)
	b.revision++
	return w.viewLocked(b.cfg), nil
}

// Weapon reports one registered weapon.
func (b *WeaponHeatBoard) Weapon(weaponID string) (WeaponView, bool, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	w, ok := b.weapons[weaponID]
	if !ok {
		return WeaponView{}, false, nil
	}
	return w.viewLocked(b.cfg), true, nil
}

// Weapons reports every registered weapon in ascending identifier order.
func (b *WeaponHeatBoard) Weapons() ([]WeaponView, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	ids := make([]string, 0, len(b.weapons))
	for id := range b.weapons {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	views := make([]WeaponView, 0, len(ids))
	for _, id := range ids {
		views = append(views, b.weapons[id].viewLocked(b.cfg))
	}
	return views, nil
}

// Fire records one shot and settles its heat. The weapon must exist and must
// not be overheated, the shot sequence must not be empty or already recorded,
// the heat must be positive and the weapon must stay within MaxShots. The heat
// of the weapon is always the sum of its live shots minus the heat carried
// away, capped at zero; reaching the effective ceiling locks the weapon by
// overheat. An accepted shot advances the revision.
func (b *WeaponHeatBoard) Fire(weaponID, shotID string, heat int) (WeaponView, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if shotID == "" || heat <= 0 {
		b.stats.Rejected++
		return WeaponView{}, ErrInvalidArgument
	}
	w, ok := b.weapons[weaponID]
	if !ok {
		b.stats.Rejected++
		return WeaponView{}, ErrWeaponUnknown
	}
	if w.overheated {
		b.stats.Rejected++
		return WeaponView{}, ErrOverheated
	}
	if _, exists := w.shots[shotID]; exists {
		b.stats.Rejected++
		return WeaponView{}, ErrShotExists
	}
	if w.liveShots >= b.cfg.MaxShots {
		b.stats.Rejected++
		return WeaponView{}, ErrShotLimit
	}
	w.rev++
	shot := &heatShotState{view: ShotView{
		WeaponID: weaponID,
		ShotID:   shotID,
		Heat:     heat,
		Voided:   false,
		Revision: w.rev,
	}}
	w.shots[shotID] = shot
	w.shotOrder = append(w.shotOrder, shotID)
	w.liveSum += heat
	w.liveShots++
	b.revision++
	if heatLocked(w) >= effectiveMaxLocked(w, b.cfg) {
		w.overheated = true
	}
	return w.viewLocked(b.cfg), nil
}

// VoidShot voids one recorded shot. The weapon and the shot must exist and the
// shot must not already be voided. Voiding removes the shot from the heat
// ledger; a weapon that is overheated unlocks as soon as the recomputed heat
// is at or below the safe line. An accepted void advances the revision.
func (b *WeaponHeatBoard) VoidShot(weaponID, shotID string) (WeaponView, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	w, ok := b.weapons[weaponID]
	if !ok {
		b.stats.Rejected++
		return WeaponView{}, ErrWeaponUnknown
	}
	shot, ok := w.shots[shotID]
	if !ok {
		b.stats.Rejected++
		return WeaponView{}, ErrShotUnknown
	}
	if shot.view.Voided {
		b.stats.Rejected++
		return WeaponView{}, ErrShotVoided
	}
	shot.view.Voided = true
	w.liveSum -= shot.view.Heat
	w.liveShots--
	w.voidedCount++
	w.rev++
	shot.view.Revision = w.rev
	b.revision++
	b.unlockIfSafeLocked(w)
	return w.viewLocked(b.cfg), nil
}

// Shot reports one recorded shot, voided shots included. A sequence the weapon
// never recorded reports no shot.
func (b *WeaponHeatBoard) Shot(weaponID, shotID string) (ShotView, bool, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	w, ok := b.weapons[weaponID]
	if !ok {
		return ShotView{}, false, nil
	}
	shot, ok := w.shots[shotID]
	if !ok {
		return ShotView{}, false, nil
	}
	return shot.view, true, nil
}

// Shots reports every shot of one weapon in ascending sequence identifier
// order, voided shots included.
func (b *WeaponHeatBoard) Shots(weaponID string) ([]ShotView, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	w, ok := b.weapons[weaponID]
	if !ok {
		return nil, ErrWeaponUnknown
	}
	ids := make([]string, 0, len(w.shots))
	for id := range w.shots {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	shots := make([]ShotView, 0, len(ids))
	for _, id := range ids {
		shots = append(shots, w.shots[id].view)
	}
	return shots, nil
}

// applyCoolTicksLocked settles ticks one at a time so that every tick uses the
// rate of the band occupied at the start of that tick. It returns the total
// heat removed and whether the pass released an overheat lock. The caller
// holds b.mu.
func (b *WeaponHeatBoard) applyCoolTicksLocked(w *heatWeaponState, ticks int) (int, bool) {
	removedTotal := 0
	unlocked := false
	for tick := 0; tick < ticks; tick++ {
		heat := heatLocked(w)
		if heat <= 0 {
			break
		}
		maxHeat := effectiveMaxLocked(w, b.cfg)
		step := rateForBand(b.cfg, bandForHeat(heat, maxHeat))
		if step > heat {
			step = heat
		}
		w.dissipated += step
		removedTotal += step
		if b.unlockIfSafeLocked(w) {
			unlocked = true
		}
	}
	return removedTotal, unlocked
}

// Cool applies a number of cooling ticks to one weapon. The weapon must exist,
// the tick count must be positive and a heat sink must be fitted. Every tick
// uses the rate of the band the weapon sits in at that moment, and a weapon
// that is overheated unlocks as soon as the heat is at or below the safe
// line. A pass that removes heat advances the revision.
func (b *WeaponHeatBoard) Cool(weaponID string, ticks int) (CoolReport, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if ticks <= 0 {
		b.stats.Rejected++
		return CoolReport{}, ErrInvalidArgument
	}
	w, ok := b.weapons[weaponID]
	if !ok {
		b.stats.Rejected++
		return CoolReport{}, ErrWeaponUnknown
	}
	if !w.sink {
		b.stats.Rejected++
		return CoolReport{}, ErrSinkMissing
	}
	before := heatLocked(w)
	removed, _ := b.applyCoolTicksLocked(w, ticks)
	after := heatLocked(w)
	if removed > 0 {
		b.revision++
		w.rev++
	}
	maxHeat := effectiveMaxLocked(w, b.cfg)
	return CoolReport{
		WeaponID: weaponID,
		Ticks:    ticks,
		Before:   before,
		After:    after,
		Removed:  removed,
		Band:     bandForHeat(after, maxHeat),
		Revision: w.rev,
	}, nil
}

// Heat reports the current heat of one weapon.
func (b *WeaponHeatBoard) Heat(weaponID string) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	w, ok := b.weapons[weaponID]
	if !ok {
		return 0, ErrWeaponUnknown
	}
	return heatLocked(w), nil
}

// HeatRatio reports the current heat as a percentage of the effective ceiling,
// rounded down.
func (b *WeaponHeatBoard) HeatRatio(weaponID string) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	w, ok := b.weapons[weaponID]
	if !ok {
		return 0, ErrWeaponUnknown
	}
	return heatLocked(w) * 100 / effectiveMaxLocked(w, b.cfg), nil
}

// HeatBand reports the band one weapon currently sits in.
func (b *WeaponHeatBoard) HeatBand(weaponID string) (BandView, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	w, ok := b.weapons[weaponID]
	if !ok {
		return BandView{}, ErrWeaponUnknown
	}
	heat := heatLocked(w)
	maxHeat := effectiveMaxLocked(w, b.cfg)
	return BandView{
		WeaponID:   weaponID,
		MaxHeat:    maxHeat,
		Heat:       heat,
		Band:       bandForHeat(heat, maxHeat),
		Overheated: w.overheated,
	}, nil
}

// bandMembersLocked returns the sorted ids in one band. It is the single
// implementation behind WeaponsInBand so the listing can never drift from the
// per-weapon temperature classification.
func (b *WeaponHeatBoard) bandMembersLocked(band string) []string {
	ids := make([]string, 0, len(b.weapons))
	for id, w := range b.weapons {
		if bandForHeat(heatLocked(w), effectiveMaxLocked(w, b.cfg)) == band {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	return ids
}

// WeaponsInBand reports, in ascending identifier order, every weapon whose
// current heat sits in the given band.
func (b *WeaponHeatBoard) WeaponsInBand(band string) ([]string, error) {
	if band != HeatCold && band != HeatWarm && band != HeatHot {
		return nil, ErrInvalidArgument
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.bandMembersLocked(band), nil
}

// StripSink removes the heat sink of one weapon. The weapon must exist and
// must still carry a sink. After the strip the weapon rejects every cooling
// pass. An accepted strip advances the revision.
func (b *WeaponHeatBoard) StripSink(weaponID string) (WeaponView, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	w, ok := b.weapons[weaponID]
	if !ok {
		b.stats.Rejected++
		return WeaponView{}, ErrWeaponUnknown
	}
	if !w.sink {
		b.stats.Rejected++
		return WeaponView{}, ErrSinkMissing
	}
	w.sink = false
	w.rev++
	b.revision++
	b.stats.SinkStrips++
	return w.viewLocked(b.cfg), nil
}

// Sink reports whether one weapon still carries a heat sink.
func (b *WeaponHeatBoard) Sink(weaponID string) (bool, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	w, ok := b.weapons[weaponID]
	if !ok {
		return false, ErrWeaponUnknown
	}
	return w.sink, nil
}

// Overheated reports whether one weapon is locked by overheat.
func (b *WeaponHeatBoard) Overheated(weaponID string) (bool, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	w, ok := b.weapons[weaponID]
	if !ok {
		return false, ErrWeaponUnknown
	}
	return w.overheated, nil
}

// Sweep applies one cooling tick to at most SweepBudget weapons, oldest first.
// The pass continues where the previous pass stopped and wraps around at the
// end of the weapon table. A weapon without a heat sink is inspected but not
// cooled. A pass that removes heat advances the revision per cooled weapon.
// The work of one pass is O(SweepBudget) regardless of the fleet size because
// the cursor walks the registration ring directly.
func (b *WeaponHeatBoard) Sweep() (SweepReport, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.stats.Sweeps++
	report := SweepReport{}
	n := len(b.sweepOrder)
	budget := b.cfg.SweepBudget
	examined := 0
	cooled := 0
	if budget > 0 && n > 0 {
		for examined < budget && examined < n {
			id := b.sweepOrder[b.sweepAt%n]
			b.sweepAt = (b.sweepAt + 1) % n
			examined++
			w := b.weapons[id]
			if w == nil || !w.sink {
				continue
			}
			removed, _ := b.applyCoolTicksLocked(w, 1)
			if removed > 0 {
				cooled++
				w.rev++
				b.revision++
			}
		}
	}
	report.Examined = examined
	report.Cooled = cooled
	report.Remaining = n - examined
	report.BudgetLeft = budget - examined
	if report.BudgetLeft < 0 {
		report.BudgetLeft = 0
	}
	return report, nil
}

// Validate checks that every shot ledger, heat value, band listing, overheat
// lock and counter agrees with the registered weapons.
func (b *WeaponHeatBoard) Validate() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if err := validateHeatConfig(b.cfg); err != nil {
		return fmt.Errorf("%w: configuration is invalid: %v", ErrInvariant, err)
	}
	if len(b.sweepOrder) != len(b.weapons) {
		return fmt.Errorf("%w: sweep order length %d does not match %d weapons", ErrInvariant, len(b.sweepOrder), len(b.weapons))
	}
	orderSeen := make(map[string]struct{}, len(b.sweepOrder))
	for _, id := range b.sweepOrder {
		if _, dup := orderSeen[id]; dup {
			return fmt.Errorf("%w: duplicate sweep order entry %q", ErrInvariant, id)
		}
		orderSeen[id] = struct{}{}
		if _, ok := b.weapons[id]; !ok {
			return fmt.Errorf("%w: sweep order references unknown weapon %q", ErrInvariant, id)
		}
	}
	for _, w := range b.weapons {
		var ledgerSum int
		liveCount, voidCount := 0, 0
		seenShots := make(map[string]struct{}, len(w.shots))
		for id, shot := range w.shots {
			if _, dup := seenShots[id]; dup {
				return fmt.Errorf("%w: weapon %q has duplicate shot %q", ErrInvariant, w.id, id)
			}
			seenShots[id] = struct{}{}
			if shot.view.WeaponID != w.id || shot.view.ShotID != id {
				return fmt.Errorf("%w: weapon %q shot key/view mismatch", ErrInvariant, w.id)
			}
			if shot.view.Heat <= 0 {
				return fmt.Errorf("%w: weapon %q shot %q has non-positive heat", ErrInvariant, w.id, id)
			}
			if shot.view.Voided {
				voidCount++
			} else {
				ledgerSum += shot.view.Heat
				liveCount++
			}
		}
		if ledgerSum != w.liveSum || liveCount != w.liveShots || voidCount != w.voidedCount {
			return fmt.Errorf("%w: weapon %q ledger projection disagrees with shot ledger", ErrInvariant, w.id)
		}
		if w.dissipated < 0 {
			return fmt.Errorf("%w: weapon %q negative dissipated heat", ErrInvariant, w.id)
		}
		heat := heatLocked(w)
		maxHeat := effectiveMaxLocked(w, b.cfg)
		if heat >= maxHeat && !w.overheated {
			return fmt.Errorf("%w: weapon %q heat %d reaches ceiling %d without lock", ErrInvariant, w.id, heat, maxHeat)
		}
		if w.overheated && heat <= b.cfg.SafeHeat {
			return fmt.Errorf("%w: weapon %q remains locked at heat %d <= safe %d", ErrInvariant, w.id, heat, b.cfg.SafeHeat)
		}
	}
	for _, band := range []string{HeatCold, HeatWarm, HeatHot} {
		listed := b.bandMembersLocked(band)
		listedSet := make(map[string]struct{}, len(listed))
		for _, id := range listed {
			listedSet[id] = struct{}{}
			w := b.weapons[id]
			if bandForHeat(heatLocked(w), effectiveMaxLocked(w, b.cfg)) != band {
				return fmt.Errorf("%w: weapon %q listed in %s but classified otherwise", ErrInvariant, id, band)
			}
		}
		for id, w := range b.weapons {
			classified := bandForHeat(heatLocked(w), effectiveMaxLocked(w, b.cfg))
			_, inList := listedSet[id]
			if (classified == band) != inList {
				return fmt.Errorf("%w: weapon %q band listing mismatch for %s", ErrInvariant, id, band)
			}
		}
	}
	return nil
}

// Snapshot exports the board as opaque bytes.
func (b *WeaponHeatBoard) Snapshot() ([]byte, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	snap := snapshotDTO{
		Magic:      snapshotMagic,
		Version:    snapshotVersion,
		Revision:   b.revision,
		Config:     b.cfg,
		Stats:      b.statsLocked(),
		SweepAt:    b.sweepAt,
		SweepOrder: append([]string(nil), b.sweepOrder...),
		Weapons:    make([]weaponSnapDTO, 0, len(b.sweepOrder)),
	}
	for _, id := range b.sweepOrder {
		w := b.weapons[id]
		if w == nil {
			continue
		}
		wd := weaponSnapDTO{
			ID:         w.id,
			MaxHeat:    w.maxHeat,
			Sink:       w.sink,
			Overheated: w.overheated,
			Dissipated: w.dissipated,
			Revision:   w.rev,
			Shots:      make([]shotSnapDTO, 0, len(w.shotOrder)),
		}
		for _, shotID := range w.shotOrder {
			shot := w.shots[shotID]
			if shot == nil {
				continue
			}
			wd.Shots = append(wd.Shots, shotSnapDTO{
				ShotID:   shot.view.ShotID,
				Heat:     shot.view.Heat,
				Voided:   shot.view.Voided,
				Revision: shot.view.Revision,
			})
		}
		snap.Weapons = append(snap.Weapons, wd)
	}
	data, err := json.Marshal(&snap)
	if err != nil {
		return nil, ErrBadSnapshot
	}
	return data, nil
}

// Restore replaces the whole board state with one snapshot atomically. A
// malformed payload is rejected and leaves the current state untouched. Shot
// void records the live board has seen are not undone by an older snapshot:
// void tombstones present in the current ledger are merged onto the restored
// ledger and the derived heat and lock state are reconciled afterwards.
func (b *WeaponHeatBoard) Restore(data []byte) error {
	if len(data) == 0 {
		return ErrBadSnapshot
	}
	var snap snapshotDTO
	if err := json.Unmarshal(data, &snap); err != nil {
		return ErrBadSnapshot
	}
	if snap.Magic != snapshotMagic || snap.Version != snapshotVersion {
		return ErrBadSnapshot
	}
	if err := validateHeatConfig(snap.Config); err != nil {
		return ErrBadSnapshot
	}

	// Decode and validate the candidate state without touching the live board.
	candidate := make(map[string]*heatWeaponState, len(snap.Weapons))
	order := make([]string, 0, len(snap.Weapons))
	for _, wd := range snap.Weapons {
		if wd.ID == "" || wd.MaxHeat <= 0 || wd.Dissipated < 0 {
			return ErrBadSnapshot
		}
		if _, dup := candidate[wd.ID]; dup {
			return ErrBadSnapshot
		}
		w := &heatWeaponState{
			id:         wd.ID,
			maxHeat:    wd.MaxHeat,
			sink:       wd.Sink,
			overheated: wd.Overheated,
			dissipated: wd.Dissipated,
			rev:        wd.Revision,
			shots:      make(map[string]*heatShotState, len(wd.Shots)),
			shotOrder:  make([]string, 0, len(wd.Shots)),
		}
		for _, sd := range wd.Shots {
			if sd.ShotID == "" || sd.Heat <= 0 {
				return ErrBadSnapshot
			}
			if _, dup := w.shots[sd.ShotID]; dup {
				return ErrBadSnapshot
			}
			w.shots[sd.ShotID] = &heatShotState{view: ShotView{
				WeaponID: wd.ID,
				ShotID:   sd.ShotID,
				Heat:     sd.Heat,
				Voided:   sd.Voided,
				Revision: sd.Revision,
			}}
			w.shotOrder = append(w.shotOrder, sd.ShotID)
			if sd.Voided {
				w.voidedCount++
			} else {
				w.liveSum += sd.Heat
				w.liveShots++
			}
		}
		candidate[wd.ID] = w
		order = append(order, wd.ID)
	}
	if len(snap.SweepOrder) > 0 {
		if len(snap.SweepOrder) != len(order) {
			return ErrBadSnapshot
		}
		seen := make(map[string]struct{}, len(snap.SweepOrder))
		for _, id := range snap.SweepOrder {
			if _, ok := candidate[id]; !ok {
				return ErrBadSnapshot
			}
			if _, dup := seen[id]; dup {
				return ErrBadSnapshot
			}
			seen[id] = struct{}{}
		}
		order = append([]string(nil), snap.SweepOrder...)
	}

	b.mu.Lock()
	defer b.mu.Unlock()

	// Carry forward every void record the live board has already seen. This is
	// the guard against an older archive reviving a voided shot: the tombstone
	// is applied to the matching shot in the restored ledger.
	for weaponID, current := range b.weapons {
		restored, ok := candidate[weaponID]
		if !ok {
			continue
		}
		for shotID, currentShot := range current.shots {
			if !currentShot.view.Voided {
				continue
			}
			restoredShot, ok := restored.shots[shotID]
			if !ok || restoredShot.view.Voided {
				continue
			}
			restoredShot.view.Voided = true
			restored.liveSum -= restoredShot.view.Heat
			restored.liveShots--
			restored.voidedCount++
		}
	}

	b.cfg = snap.Config
	b.revision = snap.Revision
	b.weapons = candidate
	b.sweepOrder = order
	if len(order) > 0 {
		b.sweepAt = snap.SweepAt % len(order)
		if snap.SweepAt < 0 {
			b.sweepAt = 0
		}
	} else {
		b.sweepAt = 0
	}
	b.stats = snap.Stats
	// Re-derive heat, bands and locks from the merged facts instead of trusting
	// the persisted lock flags of the older archive. The restored config and
	// counters are in place first so reconciliation counts unlocks normally.
	for _, w := range candidate {
		b.reconcileLockLocked(w)
	}
	return nil
}
