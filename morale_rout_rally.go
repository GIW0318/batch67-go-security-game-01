package task

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"sort"
	"sync"
)

// Errors reported by the morale board.
var (
	ErrInvalidArgument = errors.New("invalid argument")
	ErrUnitUnknown     = errors.New("unit is not registered")
	ErrUnitExists      = errors.New("unit is already registered")
	ErrUnitLimit       = errors.New("unit capacity reached")
	ErrStandardUnknown = errors.New("standard is not registered")
	ErrStandardExists  = errors.New("standard is already registered")
	ErrStandardLimit   = errors.New("standard capacity reached")
	ErrAlreadyRouted   = errors.New("unit is already routed")
	ErrNotRouted       = errors.New("unit is not routed")
	ErrAlreadyRallied  = errors.New("standard already supports the unit")
	ErrOutOfRange      = errors.New("unit is outside the standard radius")
	ErrBadSnapshot     = errors.New("malformed snapshot")
	ErrInvariant       = errors.New("board invariant violated")
)

// Unit states kept by the board.
const (
	MoraleSteady = "steady"
	MoraleRouted = "routed"
)

const (
	snapshotMagic     = "morale-board-v1"
	spatialBucketSize = 32
)

// MoraleConfig bounds one morale board. RoutThreshold is the morale at or
// below which losses send a unit into rout.
type MoraleConfig struct {
	MaxUnits      int
	MaxStandards  int
	RoutThreshold int
	SweepBudget   int
}

// UnitView reports the visible state of one unit. Supports is the number of
// standards currently holding the unit together.
type UnitView struct {
	UnitID   string
	Position int
	Base     int
	Morale   int
	State    string
	Supports int
	Revision uint64
}

// StandardView reports the visible state of one standard.
type StandardView struct {
	StandardID string
	Position   int
	Radius     int
	Bonus      int
	Active     bool
	Supporters int
	Revision   uint64
}

// RemoveStandardReport is the outcome of one accepted standard removal.
type RemoveStandardReport struct {
	StandardID string
	Released   int // units that lost the standard as a supporter
	Revision   uint64
}

// SweepReport is the outcome of one bounded morale sweep.
type SweepReport struct {
	Examined   int // units inspected in this pass
	Adjusted   int // units whose support set or state changed
	Remaining  int // units the pass did not reach
	BudgetLeft int // units the pass was allowed to inspect but did not
}

// MoraleStats counts the activity of one morale board.
type MoraleStats struct {
	Units      int
	Steady     int
	Routed     int
	Standards  int
	Supporters int
	Casualties int64
	Routs      int64
	Rallies    int64
	Releases   int64
	Sweeps     int64
	Rejected   int64
	Revision   uint64
}

// moraleUnitState is one stored unit plus the standards that hold it together.
// bonus is the sum of the bonuses in supports. It is cached so a morale lookup
// is independent of the number of units on the board.
type moraleUnitState struct {
	view     UnitView
	base     int
	routed   bool
	supports map[string]struct{}
	bonus    int
	seq      uint64

	prev   *moraleUnitState
	next   *moraleUnitState
	bucket int
	slot   int
}

// moraleStandardState is one stored standard plus the units it supports.
type moraleStandardState struct {
	view     StandardView
	position int
	radius   int
	bonus    int
	units    map[string]struct{}
	seq      uint64
}

// MoraleBoard arbitrates units, their base morale and rout state, the standards
// that hold them together, the positional index and the sweep cursor shared by
// the rout, rally and removal paths.
type MoraleBoard struct {
	cfg MoraleConfig

	mu        sync.Mutex
	revision  uint64
	sequence  uint64
	units     map[string]*moraleUnitState
	standards map[string]*moraleStandardState

	sweepHead   *moraleUnitState
	sweepTail   *moraleUnitState
	sweepCursor *moraleUnitState

	buckets map[int][]*moraleUnitState

	removedUnits     map[string]uint64
	removedStandards map[string]uint64
	stats            MoraleStats
}

// NewMoraleBoard builds a usable, empty board with the given bounds. The board
// starts at revision 0.
func NewMoraleBoard(cfg MoraleConfig) *MoraleBoard {
	return &MoraleBoard{
		cfg:              cfg,
		units:            make(map[string]*moraleUnitState),
		standards:        make(map[string]*moraleStandardState),
		buckets:          make(map[int][]*moraleUnitState),
		removedUnits:     make(map[string]uint64),
		removedStandards: make(map[string]uint64),
	}
}

func validConfig(cfg MoraleConfig) bool {
	return cfg.MaxUnits > 0 && cfg.MaxStandards > 0 &&
		cfg.RoutThreshold >= 0 && cfg.RoutThreshold <= 100 &&
		cfg.SweepBudget > 0
}

func unitState(u *moraleUnitState) string {
	if u.routed && len(u.supports) == 0 {
		return MoraleRouted
	}
	return MoraleSteady
}

func withinRange(u *moraleUnitState, s *moraleStandardState) bool {
	delta := u.view.Position - s.position
	if delta < 0 {
		delta = -delta
	}
	return delta <= s.radius
}

func (b *MoraleBoard) reject(err error) error {
	b.stats.Rejected++
	return err
}

func (b *MoraleBoard) syncUnitView(u *moraleUnitState) {
	u.view.Base = u.base
	u.view.Morale = u.base + u.bonus
	u.view.Supports = len(u.supports)
	u.view.State = unitState(u)
}

func (b *MoraleBoard) syncStandardView(s *moraleStandardState) {
	s.view.Supporters = len(s.units)
	s.view.Active = true
}

func (b *MoraleBoard) addSupport(u *moraleUnitState, s *moraleStandardState) {
	if u.supports == nil {
		u.supports = make(map[string]struct{}, 4)
	}
	if s.units == nil {
		s.units = make(map[string]struct{}, 4)
	}
	u.supports[s.view.StandardID] = struct{}{}
	s.units[u.view.UnitID] = struct{}{}
	u.bonus += s.bonus
	b.stats.Supporters++
	b.syncStandardView(s)
	s.view.Revision = b.revision
}

func (b *MoraleBoard) removeSupport(u *moraleUnitState, s *moraleStandardState) bool {
	if _, ok := u.supports[s.view.StandardID]; !ok {
		return false
	}
	delete(u.supports, s.view.StandardID)
	delete(s.units, u.view.UnitID)
	u.bonus -= s.bonus
	b.stats.Supporters--
	b.syncStandardView(s)
	s.view.Revision = b.revision
	return true
}

func (b *MoraleBoard) releaseSupports(u *moraleUnitState) int {
	released := 0
	for standardID := range u.supports {
		if s, ok := b.standards[standardID]; ok {
			b.removeSupport(u, s)
		} else {
			delete(u.supports, standardID)
			b.stats.Supporters--
		}
		released++
	}
	u.bonus = 0
	return released
}

func (b *MoraleBoard) transitionStats(u *moraleUnitState, from, to string) {
	if from == to {
		return
	}
	if from == MoraleSteady {
		b.stats.Steady--
	} else if from == MoraleRouted {
		b.stats.Routed--
	}
	if to == MoraleSteady {
		b.stats.Steady++
	} else if to == MoraleRouted {
		b.stats.Routed++
	}
}

func (b *MoraleBoard) appendSweep(u *moraleUnitState) {
	u.prev = b.sweepTail
	u.next = nil
	if b.sweepTail == nil {
		b.sweepHead = u
	} else {
		b.sweepTail.next = u
	}
	b.sweepTail = u
}

func (b *MoraleBoard) unlinkSweep(u *moraleUnitState) {
	if u.prev == nil {
		b.sweepHead = u.next
	} else {
		u.prev.next = u.next
	}
	if u.next == nil {
		b.sweepTail = u.prev
	} else {
		u.next.prev = u.prev
	}
	if b.sweepCursor == u {
		b.sweepCursor = u.next
		if b.sweepCursor == nil {
			b.sweepCursor = b.sweepHead
		}
	}
	u.prev = nil
	u.next = nil
}

func bucketFor(position int) int {
	return position / spatialBucketSize
}

func (b *MoraleBoard) addToBucket(u *moraleUnitState) {
	bucket := bucketFor(u.view.Position)
	u.bucket = bucket
	u.slot = len(b.buckets[bucket])
	b.buckets[bucket] = append(b.buckets[bucket], u)
}

func (b *MoraleBoard) removeFromBucket(u *moraleUnitState) {
	list := b.buckets[u.bucket]
	if u.slot < 0 || u.slot >= len(list) || list[u.slot] != u {
		for index, candidate := range list {
			if candidate == u {
				u.slot = index
				break
			}
		}
	}
	if u.slot < 0 || u.slot >= len(list) || list[u.slot] != u {
		return
	}
	last := len(list) - 1
	list[u.slot] = list[last]
	list[last].slot = u.slot
	list[last] = nil
	list = list[:last]
	if len(list) == 0 {
		delete(b.buckets, u.bucket)
	} else {
		b.buckets[u.bucket] = list
	}
	u.slot = -1
}

// Config returns the bounds the board was built with.
func (b *MoraleBoard) Config() (MoraleConfig, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.cfg, nil
}

// Configure replaces the bounds without touching units, standards or supports.
// Every bound must be positive and the rout threshold must fall between zero
// and one hundred. A successful configuration advances the revision; existing
// records are preserved even when a new bound is smaller than the current
// population.
func (b *MoraleBoard) Configure(cfg MoraleConfig) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !validConfig(cfg) {
		return b.reject(ErrInvalidArgument)
	}
	b.cfg = cfg
	b.revision++
	return nil
}

// Revision reports the current revision of the board.
func (b *MoraleBoard) Revision() (uint64, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.revision, nil
}

// Stats returns the counters of the board.
func (b *MoraleBoard) Stats() (MoraleStats, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	stats := b.stats
	stats.Revision = b.revision
	return stats, nil
}

// AddUnit registers one unit at one position with a base morale between zero
// and one hundred. The identifier must not be empty, the position must not be
// negative, the identifier must be unused and the board must stay within
// MaxUnits. A unit whose base morale is at or below the rout threshold starts
// routed. An accepted registration advances the revision.
func (b *MoraleBoard) AddUnit(unitID string, position, morale int) (UnitView, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if unitID == "" || position < 0 || morale < 0 || morale > 100 {
		return UnitView{}, b.reject(ErrInvalidArgument)
	}
	if _, ok := b.units[unitID]; ok {
		return UnitView{}, b.reject(ErrUnitExists)
	}
	if len(b.units) >= b.cfg.MaxUnits {
		return UnitView{}, b.reject(ErrUnitLimit)
	}

	b.sequence++
	b.revision++
	u := &moraleUnitState{
		base:   morale,
		routed: morale <= b.cfg.RoutThreshold,
		seq:    b.sequence,
		slot:   -1,
	}
	u.view = UnitView{
		UnitID:   unitID,
		Position: position,
		Revision: b.revision,
	}
	b.syncUnitView(u)
	b.units[unitID] = u
	b.appendSweep(u)
	b.addToBucket(u)
	b.stats.Units++
	if u.view.State == MoraleRouted {
		b.stats.Routed++
	} else {
		b.stats.Steady++
	}
	return u.view, nil
}

// RemoveUnit removes one unit and releases every standard that was holding it
// together. Unknown units are rejected. An accepted removal advances the
// revision.
func (b *MoraleBoard) RemoveUnit(unitID string) (UnitView, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	u, ok := b.units[unitID]
	if !ok {
		return UnitView{}, b.reject(ErrUnitUnknown)
	}

	oldState := u.view.State
	b.sequence++
	b.revision++
	b.removedUnits[unitID] = b.sequence
	b.releaseSupports(u)
	b.syncUnitView(u)
	if oldState == MoraleSteady {
		b.stats.Steady--
	} else {
		b.stats.Routed--
	}
	delete(b.units, unitID)
	b.unlinkSweep(u)
	b.removeFromBucket(u)
	b.stats.Units--
	u.view.Revision = b.revision
	return u.view, nil
}

// Unit reports one registered unit.
func (b *MoraleBoard) Unit(unitID string) (UnitView, bool, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	u, ok := b.units[unitID]
	if !ok {
		return UnitView{}, false, nil
	}
	return u.view, true, nil
}

// Units reports every registered unit in ascending identifier order.
func (b *MoraleBoard) Units() ([]UnitView, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	views := make([]UnitView, 0, len(b.units))
	for _, u := range b.units {
		views = append(views, u.view)
	}
	sort.Slice(views, func(i, j int) bool { return views[i].UnitID < views[j].UnitID })
	return views, nil
}

// UnitsByState reports, in ascending identifier order, every unit currently in
// the given state. An unknown state reports an empty list.
func (b *MoraleBoard) UnitsByState(state string) ([]string, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	ids := make([]string, 0)
	if state != MoraleSteady && state != MoraleRouted {
		return ids, nil
	}
	for id, u := range b.units {
		if u.view.State == state {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	return ids, nil
}

// Morale reports the current morale of one unit.
func (b *MoraleBoard) Morale(unitID string) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	u, ok := b.units[unitID]
	if !ok {
		return 0, b.reject(ErrUnitUnknown)
	}
	return u.view.Morale, nil
}

// addNearbySupportsForRalliedUnit preserves the old rallied formation: when
// its morale is recomputed by a casualty, standards that have since arrived in
// range participate in the same support fact. Ordinary registration still does
// not create support; that remains an explicit Rally operation.
func (b *MoraleBoard) addNearbySupportsForRalliedUnit(u *moraleUnitState) {
	if !u.routed || len(u.supports) == 0 || unitState(u) != MoraleSteady {
		return
	}
	for standardID, s := range b.standards {
		if _, exists := u.supports[standardID]; exists {
			continue
		}
		if withinRange(u, s) {
			b.addSupport(u, s)
		}
	}
}

// Casualty applies losses to one unit. The losses must be positive and the
// unit must exist. The base morale drops by the losses without going below
// zero; a unit whose resulting morale is at or below the rout threshold
// switches to routed and loses every standard that was holding it together. An
// accepted casualty advances the revision.
func (b *MoraleBoard) Casualty(unitID string, losses int) (UnitView, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	u, ok := b.units[unitID]
	if !ok {
		return UnitView{}, b.reject(ErrUnitUnknown)
	}
	if losses <= 0 {
		return UnitView{}, b.reject(ErrInvalidArgument)
	}

	from := unitState(u)
	b.revision++
	b.addNearbySupportsForRalliedUnit(u)
	u.base -= losses
	if u.base < 0 {
		u.base = 0
	}
	b.syncUnitView(u)
	if u.base+u.bonus <= b.cfg.RoutThreshold {
		u.routed = true
		b.releaseSupports(u)
	}
	b.syncUnitView(u)
	to := unitState(u)
	b.transitionStats(u, from, to)
	if from == MoraleSteady && to == MoraleRouted {
		b.stats.Routs++
	}
	u.view.Revision = b.revision
	b.stats.Casualties += int64(losses)
	return u.view, nil
}

// Rout sends one unit into rout. The unit must exist and must not already be
// routed; every standard holding it together is released. An accepted rout
// advances the revision.
func (b *MoraleBoard) Rout(unitID string) (UnitView, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	u, ok := b.units[unitID]
	if !ok {
		return UnitView{}, b.reject(ErrUnitUnknown)
	}
	if u.view.State == MoraleRouted {
		return UnitView{}, b.reject(ErrAlreadyRouted)
	}

	b.revision++
	b.releaseSupports(u)
	u.routed = true
	b.syncUnitView(u)
	if u.view.State == MoraleRouted {
		b.stats.Steady--
		b.stats.Routed++
	}
	u.view.Revision = b.revision
	b.stats.Routs++
	return u.view, nil
}

// Rally lets one standard hold one routed unit together. The unit and the
// standard must exist, the standard must not already support the unit, the
// unit must be routed and its position must fall inside the standard radius.
// An accepted rally makes the unit steady again, raises its morale by the
// standard bonus and advances the revision.
func (b *MoraleBoard) Rally(unitID, standardID string) (UnitView, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	u, ok := b.units[unitID]
	if !ok {
		return UnitView{}, b.reject(ErrUnitUnknown)
	}
	s, ok := b.standards[standardID]
	if !ok {
		return UnitView{}, b.reject(ErrStandardUnknown)
	}
	if _, exists := u.supports[standardID]; exists {
		return UnitView{}, b.reject(ErrAlreadyRallied)
	}
	if u.view.State != MoraleRouted {
		return UnitView{}, b.reject(ErrNotRouted)
	}
	if !withinRange(u, s) {
		return UnitView{}, b.reject(ErrOutOfRange)
	}

	b.revision++
	b.addSupport(u, s)
	u.routed = true
	b.syncUnitView(u)
	b.stats.Steady++
	b.stats.Routed--
	b.stats.Rallies++
	u.view.Revision = b.revision
	s.view.Revision = b.revision
	return u.view, nil
}

// MoveUnit changes the position of one unit. The position must not be
// negative. Supports are re-validated by the next sweep, not by the move
// itself. An accepted move advances the revision.
func (b *MoraleBoard) MoveUnit(unitID string, position int) (UnitView, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	u, ok := b.units[unitID]
	if !ok {
		return UnitView{}, b.reject(ErrUnitUnknown)
	}
	if position < 0 {
		return UnitView{}, b.reject(ErrInvalidArgument)
	}

	b.revision++
	b.removeFromBucket(u)
	u.view.Position = position
	b.addToBucket(u)
	b.syncUnitView(u)
	u.view.Revision = b.revision
	return u.view, nil
}

// Rallied reports, in ascending identifier order, every standard currently
// holding one unit together.
func (b *MoraleBoard) Rallied(unitID string) ([]string, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	u, ok := b.units[unitID]
	if !ok {
		return nil, b.reject(ErrUnitUnknown)
	}
	ids := make([]string, 0, len(u.supports))
	for standardID := range u.supports {
		ids = append(ids, standardID)
	}
	sort.Strings(ids)
	return ids, nil
}

// AddStandard registers one standard at one position with one radius and one
// morale bonus. The identifier must not be empty, the position must not be
// negative, the radius and the bonus must be positive, the identifier must be
// unused and the board must stay within MaxStandards. An accepted registration
// advances the revision.
func (b *MoraleBoard) AddStandard(standardID string, position, radius, bonus int) (StandardView, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if standardID == "" || position < 0 || radius <= 0 || bonus <= 0 {
		return StandardView{}, b.reject(ErrInvalidArgument)
	}
	if _, ok := b.standards[standardID]; ok {
		return StandardView{}, ErrStandardExists
	}
	if len(b.standards) >= b.cfg.MaxStandards {
		return StandardView{}, b.reject(ErrStandardLimit)
	}

	b.sequence++
	b.revision++
	s := &moraleStandardState{
		position: position,
		radius:   radius,
		bonus:    bonus,
		seq:      b.sequence,
	}
	s.view = StandardView{
		StandardID: standardID,
		Position:   position,
		Radius:     radius,
		Bonus:      bonus,
		Active:     true,
		Revision:   b.revision,
	}
	b.standards[standardID] = s
	b.stats.Standards++
	return s.view, nil
}

// RemoveStandard removes one standard and releases every unit it was holding
// together; units that owed their steadiness only to that standard fall back
// to routed. Unknown standards are rejected. An accepted removal advances the
// revision.
func (b *MoraleBoard) RemoveStandard(standardID string) (RemoveStandardReport, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	s, ok := b.standards[standardID]
	if !ok {
		return RemoveStandardReport{}, b.reject(ErrStandardUnknown)
	}

	b.sequence++
	b.revision++
	b.removedStandards[standardID] = b.sequence
	delete(b.standards, standardID)
	b.stats.Standards--
	released := len(s.units)
	for unitID := range s.units {
		u, exists := b.units[unitID]
		if !exists {
			continue
		}
		from := unitState(u)
		delete(u.supports, standardID)
		u.bonus -= s.bonus
		b.stats.Supporters--
		b.syncUnitView(u)
		to := unitState(u)
		b.transitionStats(u, from, to)
		u.view.Revision = b.revision
	}
	b.stats.Releases += int64(released)
	return RemoveStandardReport{
		StandardID: standardID,
		Released:   released,
		Revision:   b.revision,
	}, nil
}

// Standard reports one registered standard.
func (b *MoraleBoard) Standard(standardID string) (StandardView, bool, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	s, ok := b.standards[standardID]
	if !ok {
		return StandardView{}, false, nil
	}
	return s.view, true, nil
}

// Standards reports every registered standard in ascending identifier order.
func (b *MoraleBoard) Standards() ([]StandardView, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	views := make([]StandardView, 0, len(b.standards))
	for _, s := range b.standards {
		views = append(views, s.view)
	}
	sort.Slice(views, func(i, j int) bool { return views[i].StandardID < views[j].StandardID })
	return views, nil
}

// UnitsInRange reports, in ascending identifier order, every unit whose
// position falls inside the radius of one registered standard. The answer only
// depends on current positions, not on which units the standard is holding
// together.
func (b *MoraleBoard) UnitsInRange(standardID string) ([]string, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	s, ok := b.standards[standardID]
	if !ok {
		return nil, b.reject(ErrStandardUnknown)
	}
	return b.unitsInRangeLocked(s), nil
}

func (b *MoraleBoard) unitsInRangeLocked(s *moraleStandardState) []string {
	lo := s.position - s.radius
	if lo < 0 {
		lo = 0
	}
	hi := s.position + s.radius
	if hi < s.position {
		hi = int(^uint(0) >> 1)
	}
	loBucket := bucketFor(lo)
	hiBucket := bucketFor(hi)
	ids := make([]string, 0)

	inRange := func(u *moraleUnitState) bool {
		return withinRange(u, s)
	}
	if hiBucket-loBucket+1 > len(b.buckets) {
		for _, list := range b.buckets {
			for _, u := range list {
				if inRange(u) {
					ids = append(ids, u.view.UnitID)
				}
			}
		}
	} else {
		for bucket := loBucket; bucket <= hiBucket; bucket++ {
			for _, u := range b.buckets[bucket] {
				if inRange(u) {
					ids = append(ids, u.view.UnitID)
				}
			}
		}
	}
	sort.Strings(ids)
	return ids
}

// Sweep re-validates at most SweepBudget units, oldest first, and reports how
// many it inspected, how many it adjusted, how many are left and how much of
// the budget was unused. The pass continues where the previous pass stopped
// and wraps around at the end of the unit table. A unit is adjusted when a
// supporting standard is missing or out of range, or when its state changes
// after the support set is rebuilt. An adjusted unit advances the revision.
func (b *MoraleBoard) Sweep() (SweepReport, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.stats.Sweeps++

	total := len(b.units)
	limit := b.cfg.SweepBudget
	if limit < 0 {
		limit = 0
	}
	if limit > total {
		limit = total
	}
	if b.sweepCursor == nil {
		b.sweepCursor = b.sweepHead
	}

	report := SweepReport{}
	for report.Examined < limit {
		u := b.sweepCursor
		if u == nil {
			u = b.sweepHead
		}
		if u == nil {
			break
		}
		next := u.next
		if next == nil {
			next = b.sweepHead
		}
		b.sweepCursor = next
		report.Examined++

		from := u.view.State
		changed := false
		var changedStandards []*moraleStandardState
		for standardID := range u.supports {
			s, exists := b.standards[standardID]
			if !exists || !withinRange(u, s) {
				delete(u.supports, standardID)
				if exists {
					delete(s.units, u.view.UnitID)
					b.syncStandardView(s)
					changedStandards = append(changedStandards, s)
				}
				b.stats.Supporters--
				changed = true
			}
		}
		if changed {
			bonus := 0
			for standardID := range u.supports {
				if s, exists := b.standards[standardID]; exists {
					bonus += s.bonus
				}
			}
			u.bonus = bonus
			b.syncUnitView(u)
		}
		to := u.view.State
		if changed || from != to {
			b.transitionStats(u, from, to)
			b.revision++
			u.view.Revision = b.revision
			for _, s := range changedStandards {
				s.view.Revision = b.revision
			}
			report.Adjusted++
		}
	}
	report.Remaining = total - report.Examined
	report.BudgetLeft = b.cfg.SweepBudget - report.Examined
	if report.BudgetLeft < 0 {
		report.BudgetLeft = 0
	}
	return report, nil
}

// Validate checks that every support pair, unit state, standard count and
// counter agrees with the registered units and standards.
func (b *MoraleBoard) Validate() error {
	b.mu.Lock()
	defer b.mu.Unlock()

	if len(b.units) != b.stats.Units || len(b.standards) != b.stats.Standards {
		return ErrInvariant
	}
	steady, routed, supporters := 0, 0, 0
	for id, u := range b.units {
		if id != u.view.UnitID || u.base < 0 || u.base > 100 {
			return ErrInvariant
		}
		bonus := 0
		for standardID := range u.supports {
			s, ok := b.standards[standardID]
			if !ok {
				return ErrInvariant
			}
			if _, ok := s.units[id]; !ok {
				return ErrInvariant
			}
			bonus += s.bonus
			supporters++
		}
		if bonus != u.bonus || u.view.Base != u.base ||
			u.view.Morale != u.base+u.bonus ||
			u.view.Supports != len(u.supports) ||
			u.view.State != unitState(u) {
			return ErrInvariant
		}
		if u.view.State == MoraleSteady {
			steady++
		} else {
			routed++
		}
		if u.bucket != bucketFor(u.view.Position) || u.slot < 0 ||
			u.slot >= len(b.buckets[u.bucket]) || b.buckets[u.bucket][u.slot] != u {
			return ErrInvariant
		}
	}
	for id, s := range b.standards {
		if id != s.view.StandardID || s.position != s.view.Position ||
			s.radius != s.view.Radius || s.bonus != s.view.Bonus ||
			!s.view.Active || s.view.Supporters != len(s.units) {
			return ErrInvariant
		}
		for unitID := range s.units {
			u, ok := b.units[unitID]
			if !ok {
				return ErrInvariant
			}
			if _, ok := u.supports[id]; !ok {
				return ErrInvariant
			}
		}
	}
	if steady != b.stats.Steady || routed != b.stats.Routed || supporters != b.stats.Supporters {
		return ErrInvariant
	}
	if b.stats.Casualties < 0 || b.stats.Routs < 0 || b.stats.Rallies < 0 ||
		b.stats.Releases < 0 || b.stats.Sweeps < 0 || b.stats.Rejected < 0 {
		return ErrInvariant
	}
	seen := make(map[*moraleUnitState]struct{}, len(b.units))
	count := 0
	for u := b.sweepHead; u != nil; u = u.next {
		if _, exists := b.units[u.view.UnitID]; !exists {
			return ErrInvariant
		}
		if _, duplicate := seen[u]; duplicate {
			return ErrInvariant
		}
		seen[u] = struct{}{}
		if u.prev == nil && u != b.sweepHead {
			return ErrInvariant
		}
		count++
	}
	_, cursorPresent := seen[b.sweepCursor]
	if count != len(b.units) || (b.sweepTail != nil && b.sweepTail.next != nil) ||
		(b.sweepHead != nil && b.sweepHead.prev != nil) ||
		(b.sweepCursor != nil && !cursorPresent) {
		return ErrInvariant
	}
	return nil
}

type snapshotUnit struct {
	ID       string   `json:"id"`
	Position int      `json:"position"`
	Base     int      `json:"base"`
	Routed   bool     `json:"routed"`
	Supports []string `json:"supports,omitempty"`
	Sequence uint64   `json:"sequence"`
	Revision uint64   `json:"revision"`
}

type snapshotStandard struct {
	ID       string `json:"id"`
	Position int    `json:"position"`
	Radius   int    `json:"radius"`
	Bonus    int    `json:"bonus"`
	Sequence uint64 `json:"sequence"`
	Revision uint64 `json:"revision"`
}

type snapshotPayload struct {
	Version          int                `json:"version"`
	Config           MoraleConfig       `json:"config"`
	Revision         uint64             `json:"revision"`
	Sequence         uint64             `json:"sequence"`
	Stats            MoraleStats        `json:"stats"`
	Units            []snapshotUnit     `json:"units"`
	Standards        []snapshotStandard `json:"standards"`
	SweepOrder       []string           `json:"sweep_order,omitempty"`
	SweepCursor      string             `json:"sweep_cursor,omitempty"`
	RemovedUnits     map[string]uint64  `json:"removed_units,omitempty"`
	RemovedStandards map[string]uint64  `json:"removed_standards,omitempty"`
}

type snapshotEnvelope struct {
	Magic    string `json:"magic"`
	Version  int    `json:"version"`
	Payload  []byte `json:"payload"`
	Checksum []byte `json:"checksum"`
}

// Snapshot exports the board as opaque bytes.
func (b *MoraleBoard) Snapshot() ([]byte, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	payload := snapshotPayload{
		Version:          1,
		Config:           b.cfg,
		Revision:         b.revision,
		Sequence:         b.sequence,
		Stats:            b.stats,
		Units:            make([]snapshotUnit, 0, len(b.units)),
		Standards:        make([]snapshotStandard, 0, len(b.standards)),
		SweepOrder:       make([]string, 0, len(b.units)),
		RemovedUnits:     make(map[string]uint64, len(b.removedUnits)),
		RemovedStandards: make(map[string]uint64, len(b.removedStandards)),
	}
	for id, seq := range b.removedUnits {
		payload.RemovedUnits[id] = seq
	}
	for id, seq := range b.removedStandards {
		payload.RemovedStandards[id] = seq
	}
	for id, u := range b.units {
		supports := make([]string, 0, len(u.supports))
		for standardID := range u.supports {
			supports = append(supports, standardID)
		}
		sort.Strings(supports)
		payload.Units = append(payload.Units, snapshotUnit{
			ID:       id,
			Position: u.view.Position,
			Base:     u.base,
			Routed:   u.routed,
			Supports: supports,
			Sequence: u.seq,
			Revision: u.view.Revision,
		})
	}
	sort.Slice(payload.Units, func(i, j int) bool { return payload.Units[i].ID < payload.Units[j].ID })
	for id, s := range b.standards {
		payload.Standards = append(payload.Standards, snapshotStandard{
			ID:       id,
			Position: s.position,
			Radius:   s.radius,
			Bonus:    s.bonus,
			Sequence: s.seq,
			Revision: s.view.Revision,
		})
	}
	sort.Slice(payload.Standards, func(i, j int) bool { return payload.Standards[i].ID < payload.Standards[j].ID })
	for u := b.sweepHead; u != nil; u = u.next {
		payload.SweepOrder = append(payload.SweepOrder, u.view.UnitID)
	}
	if b.sweepCursor != nil {
		payload.SweepCursor = b.sweepCursor.view.UnitID
	}

	raw, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(raw)
	envelope := snapshotEnvelope{
		Magic:    snapshotMagic,
		Version:  1,
		Payload:  raw,
		Checksum: sum[:],
	}
	return json.Marshal(envelope)
}

func decodeSnapshot(data []byte) (snapshotPayload, error) {
	var payload snapshotPayload
	var envelope snapshotEnvelope
	if len(data) == 0 || json.Unmarshal(data, &envelope) != nil ||
		envelope.Magic != snapshotMagic || envelope.Version != 1 ||
		len(envelope.Payload) == 0 || len(envelope.Checksum) != sha256.Size {
		return payload, ErrBadSnapshot
	}
	sum := sha256.Sum256(envelope.Payload)
	for index, value := range sum {
		if envelope.Checksum[index] != value {
			return payload, ErrBadSnapshot
		}
	}
	if json.Unmarshal(envelope.Payload, &payload) != nil || payload.Version != 1 {
		return snapshotPayload{}, ErrBadSnapshot
	}
	return payload, nil
}

// Restore replaces the whole board state with one snapshot atomically. A
// malformed payload is rejected and leaves the current state untouched. Units
// and standards the live board has already removed are not brought back, and
// every support pair is re-checked against the restored unit and standard
// tables.
func (b *MoraleBoard) Restore(data []byte) error {
	payload, err := decodeSnapshot(data)
	if err != nil {
		b.mu.Lock()
		b.stats.Rejected++
		b.mu.Unlock()
		return ErrBadSnapshot
	}
	if !validConfig(payload.Config) {
		b.mu.Lock()
		b.stats.Rejected++
		b.mu.Unlock()
		return ErrBadSnapshot
	}
	if payload.Stats.Casualties < 0 || payload.Stats.Routs < 0 ||
		payload.Stats.Rallies < 0 || payload.Stats.Releases < 0 ||
		payload.Stats.Sweeps < 0 || payload.Stats.Rejected < 0 {
		b.mu.Lock()
		b.stats.Rejected++
		b.mu.Unlock()
		return ErrBadSnapshot
	}

	b.mu.Lock()
	defer b.mu.Unlock()

	units := make(map[string]*moraleUnitState, len(payload.Units))
	unitRecords := make(map[string]snapshotUnit, len(payload.Units))
	for _, record := range payload.Units {
		if record.ID == "" || record.Position < 0 || record.Base < 0 ||
			record.Base > 100 || record.Sequence == 0 {
			return b.reject(ErrBadSnapshot)
		}
		if _, duplicate := unitRecords[record.ID]; duplicate {
			return b.reject(ErrBadSnapshot)
		}
		if tombstone, removed := payload.RemovedUnits[record.ID]; removed && tombstone >= record.Sequence {
			continue
		}
		if tombstone, removed := b.removedUnits[record.ID]; removed && tombstone >= record.Sequence {
			continue
		}
		unitRecords[record.ID] = record
	}

	standards := make(map[string]*moraleStandardState, len(payload.Standards))
	standardRecords := make(map[string]snapshotStandard, len(payload.Standards))
	for _, record := range payload.Standards {
		if record.ID == "" || record.Position < 0 || record.Radius <= 0 ||
			record.Bonus <= 0 || record.Sequence == 0 {
			return b.reject(ErrBadSnapshot)
		}
		if _, duplicate := standardRecords[record.ID]; duplicate {
			return b.reject(ErrBadSnapshot)
		}
		if tombstone, removed := payload.RemovedStandards[record.ID]; removed && tombstone >= record.Sequence {
			continue
		}
		if tombstone, removed := b.removedStandards[record.ID]; removed && tombstone >= record.Sequence {
			continue
		}
		standardRecords[record.ID] = record
		s := &moraleStandardState{
			position: record.Position,
			radius:   record.Radius,
			bonus:    record.Bonus,
			seq:      record.Sequence,
			view: StandardView{
				StandardID: record.ID,
				Position:   record.Position,
				Radius:     record.Radius,
				Bonus:      record.Bonus,
				Active:     true,
				Revision:   record.Revision,
			},
		}
		standards[record.ID] = s
	}

	for id, record := range unitRecords {
		u := &moraleUnitState{
			base:   record.Base,
			routed: record.Routed,
			seq:    record.Sequence,
			slot:   -1,
			view: UnitView{
				UnitID:   id,
				Position: record.Position,
				Revision: record.Revision,
			},
		}
		units[id] = u
	}

	filtered := len(unitRecords) != len(payload.Units) || len(standardRecords) != len(payload.Standards)
	supporters := 0
	for id, record := range unitRecords {
		u := units[id]
		seen := make(map[string]struct{}, len(record.Supports))
		for _, standardID := range record.Supports {
			if _, duplicate := seen[standardID]; duplicate {
				continue
			}
			seen[standardID] = struct{}{}
			s, ok := standards[standardID]
			if !ok || !withinRange(u, s) {
				continue
			}
			if u.supports == nil {
				u.supports = make(map[string]struct{}, 4)
			}
			if s.units == nil {
				s.units = make(map[string]struct{}, 4)
			}
			u.supports[standardID] = struct{}{}
			s.units[id] = struct{}{}
			u.bonus += s.bonus
			supporters++
		}
		b.syncUnitView(u)
	}
	for _, s := range standards {
		b.syncStandardView(s)
	}

	stats := payload.Stats
	stats.Units = len(units)
	stats.Standards = len(standards)
	stats.Supporters = supporters
	stats.Steady = 0
	stats.Routed = 0
	for _, u := range units {
		if u.view.State == MoraleSteady {
			stats.Steady++
		} else {
			stats.Routed++
		}
	}
	stats.Revision = payload.Revision
	if filtered && stats.Revision < b.revision {
		stats.Revision = b.revision
	}

	maxSequence := payload.Sequence
	for _, record := range unitRecords {
		if record.Sequence > maxSequence {
			maxSequence = record.Sequence
		}
	}
	for _, record := range standardRecords {
		if record.Sequence > maxSequence {
			maxSequence = record.Sequence
		}
	}
	removedUnits := make(map[string]uint64, len(b.removedUnits)+len(payload.RemovedUnits))
	for id, seq := range b.removedUnits {
		removedUnits[id] = seq
		if seq > maxSequence {
			maxSequence = seq
		}
	}
	for id, seq := range payload.RemovedUnits {
		if existing, ok := removedUnits[id]; !ok || seq > existing {
			removedUnits[id] = seq
		}
		if seq > maxSequence {
			maxSequence = seq
		}
	}
	removedStandards := make(map[string]uint64, len(b.removedStandards)+len(payload.RemovedStandards))
	for id, seq := range b.removedStandards {
		removedStandards[id] = seq
		if seq > maxSequence {
			maxSequence = seq
		}
	}
	for id, seq := range payload.RemovedStandards {
		if existing, ok := removedStandards[id]; !ok || seq > existing {
			removedStandards[id] = seq
		}
		if seq > maxSequence {
			maxSequence = seq
		}
	}

	next := &MoraleBoard{
		cfg:              payload.Config,
		revision:         stats.Revision,
		sequence:         maxSequence,
		units:            units,
		standards:        standards,
		buckets:          make(map[int][]*moraleUnitState, len(units)),
		removedUnits:     removedUnits,
		removedStandards: removedStandards,
		stats:            stats,
	}

	ordered := make([]*moraleUnitState, 0, len(units))
	added := make(map[string]struct{}, len(units))
	for _, id := range payload.SweepOrder {
		if _, seen := added[id]; seen {
			continue
		}
		if u, ok := units[id]; ok {
			ordered = append(ordered, u)
			added[id] = struct{}{}
		}
	}
	remaining := make([]*moraleUnitState, 0, len(units)-len(ordered))
	for id, u := range units {
		if _, seen := added[id]; !seen {
			remaining = append(remaining, u)
		}
	}
	sort.Slice(remaining, func(i, j int) bool { return remaining[i].seq < remaining[j].seq })
	ordered = append(ordered, remaining...)
	for _, u := range ordered {
		next.appendSweep(u)
		next.addToBucket(u)
	}
	if payload.SweepCursor != "" {
		next.sweepCursor = units[payload.SweepCursor]
	}
	if next.sweepCursor == nil {
		next.sweepCursor = next.sweepHead
	}

	b.cfg = next.cfg
	b.revision = next.revision
	b.sequence = next.sequence
	b.units = next.units
	b.standards = next.standards
	b.sweepHead = next.sweepHead
	b.sweepTail = next.sweepTail
	b.sweepCursor = next.sweepCursor
	b.buckets = next.buckets
	b.removedUnits = next.removedUnits
	b.removedStandards = next.removedStandards
	b.stats = next.stats
	return nil
}
