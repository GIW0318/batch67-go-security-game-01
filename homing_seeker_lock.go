package task

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"sync"
)

// Errors reported by the homing seeker board.
var (
	ErrInvalidArgument = errors.New("invalid argument")
	ErrTargetExists    = errors.New("target already registered")
	ErrTargetMissing   = errors.New("target not registered")
	ErrTargetRetired   = errors.New("target has been retired")
	ErrTargetLimit     = errors.New("target capacity reached")
	ErrWeaponExists    = errors.New("weapon already equipped")
	ErrWeaponMissing   = errors.New("weapon not equipped")
	ErrWeaponLimit     = errors.New("weapon capacity reached")
	ErrMissileExists   = errors.New("missile already launched")
	ErrMissileMissing  = errors.New("missile not launched")
	ErrMissileLimit    = errors.New("missile capacity reached")
	ErrDecoyExists     = errors.New("decoy already deployed")
	ErrDecoyLimit      = errors.New("decoy capacity reached")
	ErrDecoyImmune     = errors.New("decoys cannot be locked")
	ErrSightBlocked    = errors.New("line of sight is blocked")
	ErrTargetLost      = errors.New("missile has no target lock")
	ErrBadSnapshot     = errors.New("malformed snapshot")
)

const (
	homingSnapshotMagic   = "gsb-homing-seeker-lock"
	homingSnapshotVersion = 1

	decoyWeight          = 10
	sightBlockWeight     = decoyWeight
	guidanceStepDistance = 20
)

// SeekerConfig bounds one homing seeker board.
type SeekerConfig struct {
	MaxTargets    int // targets the board may track
	MaxMissiles   int // missiles the board may hold
	MaxWeapons    int // weapons the board may equip
	MaxDecoys     int // decoys the board may deploy
	RecheckBudget int // missiles one recheck pass may inspect
}

// TargetView is the visible state of one target.
type TargetView struct {
	ID         string
	Kind       string
	Signature  int
	Generation uint64
	Retired    bool
	Decoys     int
}

// WeaponView is the visible state of one equipped weapon.
type WeaponView struct {
	ID         string
	LockClass  int
	Generation uint64
}

// MissileView is the visible state of one homing missile.
type MissileView struct {
	ID               string
	TargetID         string
	WeaponID         string
	TargetGeneration uint64
	WeaponGeneration uint64
	Distance         int
	Locked           bool
	Generation       uint64
}

// LockView is the visible state of one missile lock.
type LockView struct {
	MissileID        string
	TargetID         string
	WeaponID         string
	TargetGeneration uint64
	WeaponGeneration uint64
	LockGeneration   uint64
	Locked           bool
	Stale            bool
}

// DecoyView is the visible state of one deployed decoy.
type DecoyView struct {
	ID         string
	TargetID   string
	Weight     int
	Generation uint64
}

// SightReport is the outcome of one line of sight check.
type SightReport struct {
	MissileID  string
	TargetID   string
	Clear      bool
	Weight     int
	Generation uint64
	Revision   uint64
}

// TickReport is the outcome of one guidance tick.
type TickReport struct {
	Ticks      int
	Missiles   int
	Redirected int
	Generation uint64
	Revision   uint64
}

// InterceptReport is the outcome of one intercept attempt.
type InterceptReport struct {
	MissileID  string
	TargetID   string
	Hit        bool
	Distance   int
	Generation uint64
	Revision   uint64
}

// RecheckReport is the outcome of one bounded line of sight refresh.
type RecheckReport struct {
	Examined   int
	Refreshed  int
	BudgetLeft int
	Generation uint64
	Revision   uint64
}

// SeekerStats counts the activity of one homing seeker board.
type SeekerStats struct {
	Targets    int
	Missiles   int
	Locked     int
	Decoys     int
	Weapons    int
	Fires      int64
	Ticks      int64
	Redirects  int64
	Intercepts int64
	Rechecks   int64
	Rejected   int64
	Generation uint64
	Revision   uint64
}

type targetRecord struct {
	Kind        string
	Signature   int
	Generation  uint64
	Retired     bool
	DecoyWeight int
	DecoyIDs    []string
}

type weaponRecord struct {
	LockClass  int
	Generation uint64
}

type decoyRecord struct {
	TargetID   string
	Weight     int
	Generation uint64
}

type lockBinding struct {
	TargetID         string
	WeaponID         string
	TargetGeneration uint64
	WeaponGeneration uint64
	LockGeneration   uint64
	Active           bool
}

type missileRecord struct {
	AssignedWeapon string
	Distance       int
	Lock           lockBinding
}

type seekerSnapshot struct {
	Magic            string                   `json:"magic"`
	Version          int                      `json:"version"`
	Config           SeekerConfig             `json:"config"`
	Generation       uint64                   `json:"generation"`
	Revision         uint64                   `json:"revision"`
	Cursor           int                      `json:"cursor"`
	ActiveTargets    int                      `json:"activeTargets"`
	LockedCount      int                      `json:"lockedCount"`
	Stats            SeekerStats              `json:"stats"`
	Targets          map[string]targetRecord  `json:"targets"`
	Weapons          map[string]weaponRecord  `json:"weapons"`
	Decoys           map[string]decoyRecord   `json:"decoys"`
	Missiles         map[string]missileRecord `json:"missiles"`
	TargetOrder      []string                 `json:"targetOrder"`
	WeaponOrder      []string                 `json:"weaponOrder"`
	WeaponEquipOrder []string                 `json:"weaponEquipOrder"`
	MissileOrder     []string                 `json:"missileOrder"`
}

// HomingSeekerBoard arbitrates targets, weapons, missile locks, decoys and the
// line of sight facts shared by the guidance and query paths.
type HomingSeekerBoard struct {
	cfg        SeekerConfig
	mu         sync.Mutex
	generation uint64
	revision   uint64
	stats      SeekerStats

	targets          map[string]targetRecord
	weapons          map[string]weaponRecord
	decoys           map[string]decoyRecord
	missiles         map[string]missileRecord
	targetOrder      []string
	weaponOrder      []string
	weaponEquipOrder []string
	missileOrder     []string

	recheckCursor int
	activeTargets int
	lockedCount   int
}

// NewHomingSeekerBoard builds an empty board with the given bounds.
func NewHomingSeekerBoard(cfg SeekerConfig) *HomingSeekerBoard {
	return &HomingSeekerBoard{
		cfg:        cfg,
		generation: 1,
		stats:      SeekerStats{Generation: 1},
		targets:    make(map[string]targetRecord),
		weapons:    make(map[string]weaponRecord),
		decoys:     make(map[string]decoyRecord),
		missiles:   make(map[string]missileRecord),
	}
}

func validSeekerConfig(cfg SeekerConfig) bool {
	return cfg.MaxTargets > 0 &&
		cfg.MaxMissiles > 0 &&
		cfg.MaxWeapons > 0 &&
		cfg.MaxDecoys > 0 &&
		cfg.RecheckBudget > 0
}

func insertSortedID(ids *[]string, id string) {
	index := sort.SearchStrings(*ids, id)
	if index < len(*ids) && (*ids)[index] == id {
		return
	}
	*ids = append(*ids, "")
	copy((*ids)[index+1:], (*ids)[index:])
	(*ids)[index] = id
}

func removeSortedID(ids *[]string, id string) int {
	index := sort.SearchStrings(*ids, id)
	if index >= len(*ids) || (*ids)[index] != id {
		return -1
	}
	*ids = append((*ids)[:index], (*ids)[index+1:]...)
	return index
}

func (b *HomingSeekerBoard) reject(err error) error {
	b.stats.Rejected++
	return err
}

func sightIsClear(target targetRecord) bool {
	return target.DecoyWeight < sightBlockWeight
}

func (b *HomingSeekerBoard) currentStats() SeekerStats {
	stats := b.stats
	stats.Targets = b.activeTargets
	stats.Weapons = len(b.weapons)
	stats.Missiles = len(b.missiles)
	stats.Decoys = len(b.decoys)
	stats.Locked = b.lockedCount
	stats.Generation = b.generation
	stats.Revision = b.revision
	return stats
}

func (b *HomingSeekerBoard) targetView(id string, target targetRecord) TargetView {
	return TargetView{
		ID:         id,
		Kind:       target.Kind,
		Signature:  target.Signature,
		Generation: target.Generation,
		Retired:    target.Retired,
		Decoys:     len(target.DecoyIDs),
	}
}

func weaponView(id string, weapon weaponRecord) WeaponView {
	return WeaponView{ID: id, LockClass: weapon.LockClass, Generation: weapon.Generation}
}

func decoyView(id string, decoy decoyRecord) DecoyView {
	return DecoyView{ID: id, TargetID: decoy.TargetID, Weight: decoy.Weight, Generation: decoy.Generation}
}

// evaluateLock returns the authoritative current facts for a stored lock.
func (b *HomingSeekerBoard) evaluateLock(missile *missileRecord) (targetRecord, weaponRecord, bool) {
	lock := missile.Lock
	target, targetOK := b.targets[lock.TargetID]
	weapon, weaponOK := b.weapons[lock.WeaponID]
	usable := lock.Active &&
		targetOK &&
		!target.Retired &&
		weaponOK &&
		target.Generation == lock.TargetGeneration &&
		weapon.Generation == lock.WeaponGeneration &&
		sightIsClear(target)
	return target, weapon, usable
}

func (b *HomingSeekerBoard) lockView(missile *missileRecord) LockView {
	lock := missile.Lock
	_, _, locked := b.evaluateLock(missile)
	return LockView{
		MissileID:        "",
		TargetID:         lock.TargetID,
		WeaponID:         lock.WeaponID,
		TargetGeneration: lock.TargetGeneration,
		WeaponGeneration: lock.WeaponGeneration,
		LockGeneration:   lock.LockGeneration,
		Locked:           locked,
		Stale:            !locked,
	}
}

func (b *HomingSeekerBoard) missileView(id string, missile *missileRecord) MissileView {
	lock := missile.Lock
	_, _, locked := b.evaluateLock(missile)
	weaponGeneration := lock.WeaponGeneration
	if weapon, ok := b.weapons[missile.AssignedWeapon]; ok {
		weaponGeneration = weapon.Generation
	}
	return MissileView{
		ID:               id,
		TargetID:         lock.TargetID,
		WeaponID:         missile.AssignedWeapon,
		TargetGeneration: lock.TargetGeneration,
		WeaponGeneration: weaponGeneration,
		Distance:         missile.Distance,
		Locked:           locked,
		Generation:       lock.LockGeneration,
	}
}

// Config returns the bounds the board was built with.
func (b *HomingSeekerBoard) Config() SeekerConfig {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.cfg
}

// Generation reports the current board generation.
func (b *HomingSeekerBoard) Generation() uint64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.generation
}

// Revision reports the current global revision.
func (b *HomingSeekerBoard) Revision() uint64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.revision
}

// Stats returns the counters of the board.
func (b *HomingSeekerBoard) Stats() SeekerStats {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.currentStats()
}

// Target reports one registered target and its decoy count.
func (b *HomingSeekerBoard) Target(targetID string) (TargetView, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	target, ok := b.targets[targetID]
	if !ok {
		return TargetView{}, false
	}
	return b.targetView(targetID, target), true
}

// Targets reports every active target in ascending identifier order.
func (b *HomingSeekerBoard) Targets() []TargetView {
	b.mu.Lock()
	defer b.mu.Unlock()
	views := make([]TargetView, 0, b.activeTargets)
	for _, id := range b.targetOrder {
		target := b.targets[id]
		if target.Retired {
			continue
		}
		views = append(views, b.targetView(id, target))
	}
	return views
}

// Weapon reports one equipped weapon.
func (b *HomingSeekerBoard) Weapon(weaponID string) (WeaponView, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	weapon, ok := b.weapons[weaponID]
	if !ok {
		return WeaponView{}, false
	}
	return weaponView(weaponID, weapon), true
}

// Weapons reports every equipped weapon in ascending identifier order.
func (b *HomingSeekerBoard) Weapons() []WeaponView {
	b.mu.Lock()
	defer b.mu.Unlock()
	views := make([]WeaponView, 0, len(b.weaponOrder))
	for _, id := range b.weaponOrder {
		views = append(views, weaponView(id, b.weapons[id]))
	}
	return views
}

// Decoys reports the decoys of one target in ascending identifier order.
func (b *HomingSeekerBoard) Decoys(targetID string) []DecoyView {
	b.mu.Lock()
	defer b.mu.Unlock()
	target, ok := b.targets[targetID]
	if !ok {
		return []DecoyView{}
	}
	views := make([]DecoyView, 0, len(target.DecoyIDs))
	for _, decoyID := range target.DecoyIDs {
		if decoy, ok := b.decoys[decoyID]; ok {
			views = append(views, decoyView(decoyID, decoy))
		}
	}
	return views
}

// LockOf reports the lock of one missile, marking it stale when the target,
// weapon, retirement or line-of-sight fact no longer matches.
func (b *HomingSeekerBoard) LockOf(missileID string) (LockView, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	missile, ok := b.missiles[missileID]
	if !ok {
		return LockView{}, false
	}
	view := b.lockView(&missile)
	view.MissileID = missileID
	return view, true
}

// Missile reports one launched missile.
func (b *HomingSeekerBoard) Missile(missileID string) (MissileView, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	missile, ok := b.missiles[missileID]
	if !ok {
		return MissileView{}, false
	}
	return b.missileView(missileID, &missile), true
}

// Missiles reports every missile in ascending identifier order.
func (b *HomingSeekerBoard) Missiles() []MissileView {
	b.mu.Lock()
	defer b.mu.Unlock()
	views := make([]MissileView, 0, len(b.missileOrder))
	for _, id := range b.missileOrder {
		missile := b.missiles[id]
		views = append(views, b.missileView(id, &missile))
	}
	return views
}

// Configure replaces the bounds without touching registered state. Every bound
// must be positive and a successful configuration advances the generation.
func (b *HomingSeekerBoard) Configure(cfg SeekerConfig) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !validSeekerConfig(cfg) {
		return b.reject(ErrInvalidArgument)
	}
	b.cfg = cfg
	b.generation++
	b.revision++
	return nil
}

// RegisterTarget registers one active target.
func (b *HomingSeekerBoard) RegisterTarget(targetID, kind string, signature int) (TargetView, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if targetID == "" || kind == "" || signature <= 0 {
		return TargetView{}, b.reject(ErrInvalidArgument)
	}
	if _, exists := b.targets[targetID]; exists {
		return TargetView{}, b.reject(ErrTargetExists)
	}
	if b.activeTargets >= b.cfg.MaxTargets {
		return TargetView{}, b.reject(ErrTargetLimit)
	}
	target := targetRecord{Kind: kind, Signature: signature, Generation: 1}
	b.targets[targetID] = target
	insertSortedID(&b.targetOrder, targetID)
	b.activeTargets++
	b.revision++
	return b.targetView(targetID, b.targets[targetID]), nil
}

// ReplaceTarget swaps the body of one active target and advances its generation.
// Locks bound to the previous generation become stale until reconfirmed.
func (b *HomingSeekerBoard) ReplaceTarget(targetID string) (TargetView, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if targetID == "" {
		return TargetView{}, b.reject(ErrInvalidArgument)
	}
	target, ok := b.targets[targetID]
	if !ok {
		return TargetView{}, b.reject(ErrTargetMissing)
	}
	if target.Retired {
		return TargetView{}, b.reject(ErrTargetRetired)
	}
	target.Generation++
	b.targets[targetID] = target

	for missileID, missile := range b.missiles {
		if missile.Lock.Active && missile.Lock.TargetID == targetID {
			missile.Lock.Active = false
			b.lockedCount--
			b.missiles[missileID] = missile
		}
	}
	b.revision++
	return b.targetView(targetID, target), nil
}

// RemoveTarget retires one target, removes its decoys and invalidates every
// active lock bound to it. The retired record remains as an auditable tombstone.
func (b *HomingSeekerBoard) RemoveTarget(targetID string) (TargetView, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if targetID == "" {
		return TargetView{}, b.reject(ErrInvalidArgument)
	}
	target, ok := b.targets[targetID]
	if !ok {
		return TargetView{}, b.reject(ErrTargetMissing)
	}
	if target.Retired {
		return TargetView{}, b.reject(ErrTargetRetired)
	}

	for _, decoyID := range target.DecoyIDs {
		delete(b.decoys, decoyID)
	}
	target.DecoyIDs = nil
	target.DecoyWeight = 0
	target.Retired = true
	b.targets[targetID] = target
	b.activeTargets--

	for missileID, missile := range b.missiles {
		if missile.Lock.Active && missile.Lock.TargetID == targetID {
			missile.Lock.Active = false
			b.lockedCount--
			b.missiles[missileID] = missile
		}
	}
	b.revision++
	return b.targetView(targetID, target), nil
}

// EquipWeapon registers one weapon with a lock class and initial generation.
func (b *HomingSeekerBoard) EquipWeapon(weaponID string, lockClass int) (WeaponView, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if weaponID == "" || lockClass <= 0 {
		return WeaponView{}, b.reject(ErrInvalidArgument)
	}
	if _, exists := b.weapons[weaponID]; exists {
		return WeaponView{}, b.reject(ErrWeaponExists)
	}
	if len(b.weaponOrder) >= b.cfg.MaxWeapons {
		return WeaponView{}, b.reject(ErrWeaponLimit)
	}
	weapon := weaponRecord{LockClass: lockClass, Generation: 1}
	b.weapons[weaponID] = weapon
	insertSortedID(&b.weaponOrder, weaponID)
	b.weaponEquipOrder = append(b.weaponEquipOrder, weaponID)
	b.revision++
	return weaponView(weaponID, weapon), nil
}

func (b *HomingSeekerBoard) latestWeapon() (string, weaponRecord, bool) {
	if len(b.weaponEquipOrder) == 0 {
		return "", weaponRecord{}, false
	}
	weaponID := b.weaponEquipOrder[len(b.weaponEquipOrder)-1]
	weapon, ok := b.weapons[weaponID]
	return weaponID, weapon, ok
}

func newLockBinding(missile *missileRecord, targetID string, targetGeneration uint64, weaponID string, weaponGeneration uint64) lockBinding {
	lockGeneration := missile.Lock.LockGeneration + 1
	if lockGeneration == 0 {
		lockGeneration = 1
	}
	return lockBinding{
		TargetID:         targetID,
		WeaponID:         weaponID,
		TargetGeneration: targetGeneration,
		WeaponGeneration: weaponGeneration,
		LockGeneration:   lockGeneration,
		Active:           true,
	}
}

// Fire launches one missile at one currently visible target using the newest
// equipped weapon's current generation.
func (b *HomingSeekerBoard) Fire(missileID, targetID string) (MissileView, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if missileID == "" || targetID == "" {
		return MissileView{}, b.reject(ErrInvalidArgument)
	}
	if _, exists := b.missiles[missileID]; exists {
		return MissileView{}, b.reject(ErrMissileExists)
	}
	if len(b.missileOrder) >= b.cfg.MaxMissiles {
		return MissileView{}, b.reject(ErrMissileLimit)
	}
	target, ok := b.targets[targetID]
	if !ok {
		return MissileView{}, b.reject(ErrTargetMissing)
	}
	if target.Retired {
		return MissileView{}, b.reject(ErrTargetRetired)
	}
	weaponID, weapon, ok := b.latestWeapon()
	if !ok {
		return MissileView{}, b.reject(ErrWeaponMissing)
	}
	if !sightIsClear(target) {
		return MissileView{}, b.reject(ErrSightBlocked)
	}

	missile := missileRecord{
		AssignedWeapon: weaponID,
		Distance:       target.Signature,
		Lock: lockBinding{
			TargetID:         targetID,
			WeaponID:         weaponID,
			TargetGeneration: target.Generation,
			WeaponGeneration: weapon.Generation,
			LockGeneration:   1,
			Active:           true,
		},
	}
	b.missiles[missileID] = missile
	insertSortedID(&b.missileOrder, missileID)
	b.lockedCount++
	b.stats.Fires++
	b.revision++
	return b.missileView(missileID, &missile), nil
}

// DeployDecoy attaches one weight-ten decoy to an active target. Cumulative
// weight at or above the sight threshold blocks the line of sight.
func (b *HomingSeekerBoard) DeployDecoy(targetID, decoyID string) (DecoyView, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if targetID == "" || decoyID == "" {
		return DecoyView{}, b.reject(ErrInvalidArgument)
	}
	target, ok := b.targets[targetID]
	if !ok {
		return DecoyView{}, b.reject(ErrTargetMissing)
	}
	if target.Retired {
		return DecoyView{}, b.reject(ErrTargetRetired)
	}
	if _, exists := b.decoys[decoyID]; exists {
		return DecoyView{}, b.reject(ErrDecoyExists)
	}
	if len(b.decoys) >= b.cfg.MaxDecoys {
		return DecoyView{}, b.reject(ErrDecoyLimit)
	}

	target.DecoyIDs = append(target.DecoyIDs, decoyID)
	sort.Strings(target.DecoyIDs)
	target.DecoyWeight += decoyWeight
	b.targets[targetID] = target

	decoy := decoyRecord{TargetID: targetID, Weight: decoyWeight, Generation: 1}
	b.decoys[decoyID] = decoy
	b.revision++
	return decoyView(decoyID, decoy), nil
}

// SwitchWeapon assigns a currently registered weapon to one missile and
// invalidates its previous lock. A later tick reconfirms the new binding.
func (b *HomingSeekerBoard) SwitchWeapon(missileID, weaponID string) (MissileView, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if missileID == "" || weaponID == "" {
		return MissileView{}, b.reject(ErrInvalidArgument)
	}
	missile, ok := b.missiles[missileID]
	if !ok {
		return MissileView{}, b.reject(ErrMissileMissing)
	}
	if _, ok := b.weapons[weaponID]; !ok {
		return MissileView{}, b.reject(ErrWeaponMissing)
	}
	if missile.Lock.Active {
		missile.Lock.Active = false
		b.lockedCount--
	}
	missile.AssignedWeapon = weaponID
	b.missiles[missileID] = missile
	b.revision++
	return b.missileView(missileID, &missile), nil
}

// VerifyLineOfSight returns the authoritative decoy-weight sight fact for the
// target currently bound to one missile.
func (b *HomingSeekerBoard) VerifyLineOfSight(missileID string) (SightReport, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if missileID == "" {
		return SightReport{}, b.reject(ErrInvalidArgument)
	}
	missile, ok := b.missiles[missileID]
	if !ok {
		return SightReport{}, b.reject(ErrMissileMissing)
	}
	target, ok := b.targets[missile.Lock.TargetID]
	if !ok || target.Retired {
		return SightReport{}, b.reject(ErrTargetLost)
	}
	return SightReport{
		MissileID:  missileID,
		TargetID:   missile.Lock.TargetID,
		Clear:      sightIsClear(target),
		Weight:     target.DecoyWeight,
		Generation: b.generation,
		Revision:   b.revision,
	}, nil
}

// Redirect re-designates one missile to an active, visible target and creates
// a fresh lock bound to that target and the missile's current weapon.
func (b *HomingSeekerBoard) Redirect(missileID, targetID string) (LockView, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if missileID == "" || targetID == "" {
		return LockView{}, b.reject(ErrInvalidArgument)
	}
	missile, ok := b.missiles[missileID]
	if !ok {
		return LockView{}, b.reject(ErrMissileMissing)
	}
	if _, isDecoy := b.decoys[targetID]; isDecoy {
		return LockView{}, b.reject(ErrDecoyImmune)
	}
	target, ok := b.targets[targetID]
	if !ok {
		return LockView{}, b.reject(ErrTargetMissing)
	}
	if target.Retired {
		return LockView{}, b.reject(ErrTargetRetired)
	}
	if !sightIsClear(target) {
		return LockView{}, b.reject(ErrSightBlocked)
	}
	weapon, ok := b.weapons[missile.AssignedWeapon]
	if !ok {
		return LockView{}, b.reject(ErrWeaponMissing)
	}

	wasActive := missile.Lock.Active
	missile.Lock = newLockBinding(&missile, targetID, target.Generation, missile.AssignedWeapon, weapon.Generation)
	missile.Distance = target.Signature
	b.missiles[missileID] = missile
	if !wasActive {
		b.lockedCount++
	}
	b.stats.Redirects++
	b.revision++

	view := b.lockView(&missile)
	view.MissileID = missileID
	return view, nil
}

func advanceDistance(distance int, ticks int) int {
	step := guidanceStepDistance * ticks
	if distance <= step {
		return 0
	}
	return distance - step
}

// Tick advances every missile by the requested number of fixed guidance steps.
// A stale or inactive binding is reconfirmed to the same registered target when
// the current target and weapon facts and line of sight are valid.
func (b *HomingSeekerBoard) Tick(ticks int) (TickReport, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if ticks <= 0 {
		return TickReport{}, b.reject(ErrInvalidArgument)
	}

	redirected := 0
	for _, missileID := range b.missileOrder {
		missile := b.missiles[missileID]
		b.guideMissile(&missile, ticks, &redirected)
		b.missiles[missileID] = missile
	}
	b.stats.Ticks += int64(ticks)
	b.revision++
	return TickReport{
		Ticks:      ticks,
		Missiles:   len(b.missiles),
		Redirected: redirected,
		Generation: b.generation,
		Revision:   b.revision,
	}, nil
}

func (b *HomingSeekerBoard) guideMissile(missile *missileRecord, ticks int, redirected *int) {
	if _, _, usable := b.evaluateLock(missile); usable {
		missile.Distance = advanceDistance(missile.Distance, ticks)
		return
	}

	target, targetOK := b.targets[missile.Lock.TargetID]
	weapon, weaponOK := b.weapons[missile.AssignedWeapon]
	canReacquire := targetOK &&
		!target.Retired &&
		weaponOK &&
		sightIsClear(target)
	wasActive := missile.Lock.Active

	if canReacquire {
		missile.Lock = newLockBinding(
			missile,
			missile.Lock.TargetID,
			target.Generation,
			missile.AssignedWeapon,
			weapon.Generation,
		)
		if !wasActive {
			b.lockedCount++
		}
		*redirected++
		missile.Distance = advanceDistance(missile.Distance, ticks)
		return
	}

	if wasActive {
		missile.Lock.Active = false
		b.lockedCount--
	}
}

// Intercept resolves one missile. A miss at positive distance is a successful
// report with Hit=false; a hit removes the missile from the active table.
func (b *HomingSeekerBoard) Intercept(missileID string) (InterceptReport, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if missileID == "" {
		return InterceptReport{}, b.reject(ErrInvalidArgument)
	}
	missile, ok := b.missiles[missileID]
	if !ok {
		return InterceptReport{}, b.reject(ErrMissileMissing)
	}

	_, _, lockUsable := b.evaluateLock(&missile)
	if !lockUsable {
		if missile.Lock.Active {
			target, targetOK := b.targets[missile.Lock.TargetID]
			weapon, weaponOK := b.weapons[missile.Lock.WeaponID]
			bindingCurrent := targetOK &&
				!target.Retired &&
				weaponOK &&
				target.Generation == missile.Lock.TargetGeneration &&
				weapon.Generation == missile.Lock.WeaponGeneration
			if bindingCurrent && !sightIsClear(target) {
				return InterceptReport{}, b.reject(ErrSightBlocked)
			}
		}
		return InterceptReport{}, b.reject(ErrTargetLost)
	}

	if missile.Distance > 0 {
		return InterceptReport{
			MissileID:  missileID,
			TargetID:   missile.Lock.TargetID,
			Hit:        false,
			Distance:   missile.Distance,
			Generation: b.generation,
			Revision:   b.revision,
		}, nil
	}

	report := InterceptReport{
		MissileID:  missileID,
		TargetID:   missile.Lock.TargetID,
		Hit:        true,
		Distance:   0,
		Generation: b.generation,
		Revision:   b.revision,
	}
	delete(b.missiles, missileID)
	removedIndex := removeSortedID(&b.missileOrder, missileID)
	if removedIndex >= 0 && b.recheckCursor > removedIndex {
		b.recheckCursor--
	}
	if b.recheckCursor > len(b.missileOrder) {
		b.recheckCursor = 0
	}
	b.lockedCount--
	b.stats.Intercepts++
	b.revision++
	return report, nil
}

// Recheck examines at most RecheckBudget missiles from the rolling sorted
// cursor. It drops active locks whose target/weapon facts or sight are invalid.
// Only a pass that drops at least one lock advances the board generation.
func (b *HomingSeekerBoard) Recheck() (RecheckReport, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	budget := b.cfg.RecheckBudget
	total := len(b.missileOrder)
	if total == 0 {
		b.revision++
		return RecheckReport{BudgetLeft: budget, Generation: b.generation, Revision: b.revision}, nil
	}

	cursor := b.recheckCursor
	if cursor < 0 || cursor > total {
		cursor = 0
	}
	if cursor == total {
		cursor = 0
	}
	examined := budget
	if remaining := total - cursor; examined > remaining {
		examined = remaining
	}
	if examined < 0 {
		examined = 0
	}

	refreshed := 0
	for offset := 0; offset < examined; offset++ {
		missileID := b.missileOrder[cursor+offset]
		missile := b.missiles[missileID]
		if missile.Lock.Active {
			if _, _, usable := b.evaluateLock(&missile); !usable {
				missile.Lock.Active = false
				b.lockedCount--
				b.missiles[missileID] = missile
				refreshed++
			}
		}
	}

	b.recheckCursor = cursor + examined
	if b.recheckCursor >= total {
		b.recheckCursor = 0
	}
	if refreshed > 0 {
		b.generation++
		b.stats.Rechecks++
	}
	b.revision++

	budgetLeft := budget - examined
	if budgetLeft < 0 {
		budgetLeft = 0
	}
	return RecheckReport{
		Examined:   examined,
		Refreshed:  refreshed,
		BudgetLeft: budgetLeft,
		Generation: b.generation,
		Revision:   b.revision,
	}, nil
}

// Validate checks the shared target, weapon, decoy, missile and lock tables.
func (b *HomingSeekerBoard) Validate() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !validSeekerConfig(b.cfg) {
		return fmt.Errorf("%w: invalid configuration", ErrBadSnapshot)
	}
	if len(b.targetOrder) != len(b.targets) || !sort.StringsAreSorted(b.targetOrder) {
		return fmt.Errorf("%w: target order does not match target table", ErrBadSnapshot)
	}
	activeTargets := 0
	for _, id := range b.targetOrder {
		target, ok := b.targets[id]
		if !ok {
			return fmt.Errorf("%w: missing target %q", ErrBadSnapshot, id)
		}
		if target.Retired {
			if target.DecoyWeight != 0 || len(target.DecoyIDs) != 0 {
				return fmt.Errorf("%w: retired target %q still has decoys", ErrBadSnapshot, id)
			}
			continue
		}
		activeTargets++
		decoyWeight := 0
		if !sort.StringsAreSorted(target.DecoyIDs) {
			return fmt.Errorf("%w: decoy order for target %q is unsorted", ErrBadSnapshot, id)
		}
		for _, decoyID := range target.DecoyIDs {
			decoy, ok := b.decoys[decoyID]
			if !ok || decoy.TargetID != id || decoy.Weight <= 0 {
				return fmt.Errorf("%w: target %q has invalid decoy %q", ErrBadSnapshot, id, decoyID)
			}
			decoyWeight += decoy.Weight
		}
		if decoyWeight != target.DecoyWeight {
			return fmt.Errorf("%w: target %q decoy weight mismatch", ErrBadSnapshot, id)
		}
	}
	if activeTargets != b.activeTargets {
		return fmt.Errorf("%w: active target count mismatch", ErrBadSnapshot)
	}

	if len(b.weaponOrder) != len(b.weapons) || !sort.StringsAreSorted(b.weaponOrder) {
		return fmt.Errorf("%w: weapon order does not match weapon table", ErrBadSnapshot)
	}
	equipSeen := make(map[string]struct{}, len(b.weaponEquipOrder))
	for _, id := range b.weaponEquipOrder {
		if _, ok := b.weapons[id]; !ok {
			return fmt.Errorf("%w: equip order references missing weapon %q", ErrBadSnapshot, id)
		}
		if _, duplicate := equipSeen[id]; duplicate {
			return fmt.Errorf("%w: weapon %q appears twice in equip order", ErrBadSnapshot, id)
		}
		equipSeen[id] = struct{}{}
	}

	if len(b.missileOrder) != len(b.missiles) || !sort.StringsAreSorted(b.missileOrder) {
		return fmt.Errorf("%w: missile order does not match missile table", ErrBadSnapshot)
	}
	activeLocks := 0
	for _, id := range b.missileOrder {
		missile := b.missiles[id]
		if _, ok := b.weapons[missile.AssignedWeapon]; !ok {
			return fmt.Errorf("%w: missile %q references missing assigned weapon", ErrBadSnapshot, id)
		}
		lock := missile.Lock
		if lock.LockGeneration == 0 {
			return fmt.Errorf("%w: missile %q has zero lock generation", ErrBadSnapshot, id)
		}
		if !lock.Active {
			continue
		}
		activeLocks++
		target, ok := b.targets[lock.TargetID]
		if !ok || target.Retired {
			return fmt.Errorf("%w: active lock %q references unavailable target", ErrBadSnapshot, id)
		}
		weapon, ok := b.weapons[lock.WeaponID]
		if !ok {
			return fmt.Errorf("%w: active lock %q references missing weapon", ErrBadSnapshot, id)
		}
		if target.Generation != lock.TargetGeneration || weapon.Generation != lock.WeaponGeneration {
			return fmt.Errorf("%w: active lock %q generation mismatch", ErrBadSnapshot, id)
		}
	}
	if activeLocks != b.lockedCount {
		return fmt.Errorf("%w: locked count mismatch", ErrBadSnapshot)
	}
	if b.recheckCursor < 0 || b.recheckCursor > len(b.missileOrder) {
		return fmt.Errorf("%w: recheck cursor out of range", ErrBadSnapshot)
	}
	return nil
}

func validateSeekerSnapshot(snapshot *seekerSnapshot) error {
	if snapshot.Magic != homingSnapshotMagic || snapshot.Version != homingSnapshotVersion {
		return ErrBadSnapshot
	}
	if !validSeekerConfig(snapshot.Config) || snapshot.Generation == 0 {
		return ErrBadSnapshot
	}
	if !sort.StringsAreSorted(snapshot.TargetOrder) ||
		!sort.StringsAreSorted(snapshot.WeaponOrder) ||
		!sort.StringsAreSorted(snapshot.MissileOrder) {
		return ErrBadSnapshot
	}
	if len(snapshot.TargetOrder) != len(snapshot.Targets) ||
		len(snapshot.WeaponOrder) != len(snapshot.Weapons) ||
		len(snapshot.MissileOrder) != len(snapshot.Missiles) {
		return ErrBadSnapshot
	}

	activeTargets := 0
	for _, id := range snapshot.TargetOrder {
		target, ok := snapshot.Targets[id]
		if !ok || target.Kind == "" || target.Signature <= 0 || target.Generation == 0 {
			return ErrBadSnapshot
		}
		if !sort.StringsAreSorted(target.DecoyIDs) {
			return ErrBadSnapshot
		}
		weight := 0
		for _, decoyID := range target.DecoyIDs {
			decoy, ok := snapshot.Decoys[decoyID]
			if !ok || decoy.TargetID != id || decoy.Weight <= 0 || decoy.Generation == 0 {
				return ErrBadSnapshot
			}
			weight += decoy.Weight
		}
		if weight != target.DecoyWeight {
			return ErrBadSnapshot
		}
		if target.Retired {
			if target.DecoyWeight != 0 || len(target.DecoyIDs) != 0 {
				return ErrBadSnapshot
			}
		} else {
			activeTargets++
		}
	}
	if snapshot.ActiveTargets != activeTargets {
		return ErrBadSnapshot
	}

	for id, decoy := range snapshot.Decoys {
		target, ok := snapshot.Targets[decoy.TargetID]
		if !ok || target.Retired || decoy.Weight <= 0 || decoy.Generation == 0 {
			return ErrBadSnapshot
		}
		if !containsString(target.DecoyIDs, id) {
			return ErrBadSnapshot
		}
	}

	for _, id := range snapshot.WeaponOrder {
		weapon, ok := snapshot.Weapons[id]
		if !ok || weapon.LockClass <= 0 || weapon.Generation == 0 {
			return ErrBadSnapshot
		}
	}
	equipSeen := make(map[string]struct{}, len(snapshot.WeaponEquipOrder))
	for _, id := range snapshot.WeaponEquipOrder {
		if _, ok := snapshot.Weapons[id]; !ok {
			return ErrBadSnapshot
		}
		if _, duplicate := equipSeen[id]; duplicate {
			return ErrBadSnapshot
		}
		equipSeen[id] = struct{}{}
	}

	activeLocks := 0
	for _, id := range snapshot.MissileOrder {
		missile, ok := snapshot.Missiles[id]
		if !ok || missile.Distance < 0 {
			return ErrBadSnapshot
		}
		if _, ok := snapshot.Weapons[missile.AssignedWeapon]; !ok {
			return ErrBadSnapshot
		}
		lock := missile.Lock
		if lock.LockGeneration == 0 {
			return ErrBadSnapshot
		}
		if lock.Active {
			activeLocks++
			target, ok := snapshot.Targets[lock.TargetID]
			if !ok || target.Retired {
				return ErrBadSnapshot
			}
			weapon, ok := snapshot.Weapons[lock.WeaponID]
			if !ok {
				return ErrBadSnapshot
			}
			if target.Generation != lock.TargetGeneration || weapon.Generation != lock.WeaponGeneration {
				return ErrBadSnapshot
			}
		}
	}
	if snapshot.LockedCount != activeLocks {
		return ErrBadSnapshot
	}
	if snapshot.Cursor < 0 || snapshot.Cursor > len(snapshot.MissileOrder) {
		return ErrBadSnapshot
	}
	return nil
}

func containsString(values []string, wanted string) bool {
	for _, value := range values {
		if value == wanted {
			return true
		}
	}
	return false
}

// Snapshot exports the complete board as an opaque versioned byte payload.
func (b *HomingSeekerBoard) Snapshot() ([]byte, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	snapshot := seekerSnapshot{
		Magic:            homingSnapshotMagic,
		Version:          homingSnapshotVersion,
		Config:           b.cfg,
		Generation:       b.generation,
		Revision:         b.revision,
		Cursor:           b.recheckCursor,
		ActiveTargets:    b.activeTargets,
		LockedCount:      b.lockedCount,
		Stats:            b.currentStats(),
		Targets:          b.targets,
		Weapons:          b.weapons,
		Decoys:           b.decoys,
		Missiles:         b.missiles,
		TargetOrder:      b.targetOrder,
		WeaponOrder:      b.weaponOrder,
		WeaponEquipOrder: b.weaponEquipOrder,
		MissileOrder:     b.missileOrder,
	}
	data, err := json.Marshal(snapshot)
	if err != nil {
		return nil, err
	}
	return data, nil
}

// Restore replaces the whole board state from a snapshot. A malformed payload
// is rejected and leaves the current board untouched.
func (b *HomingSeekerBoard) Restore(data []byte) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(data) == 0 {
		b.stats.Rejected++
		return ErrBadSnapshot
	}

	snapshot := seekerSnapshot{}
	decoder := json.NewDecoder(bytes.NewReader(data))
	if err := decoder.Decode(&snapshot); err != nil {
		b.stats.Rejected++
		return ErrBadSnapshot
	}
	var trailing json.RawMessage
	if err := decoder.Decode(&trailing); err != io.EOF {
		b.stats.Rejected++
		return ErrBadSnapshot
	}
	if err := validateSeekerSnapshot(&snapshot); err != nil {
		b.stats.Rejected++
		return ErrBadSnapshot
	}

	if snapshot.Targets == nil {
		snapshot.Targets = make(map[string]targetRecord)
	}
	if snapshot.Weapons == nil {
		snapshot.Weapons = make(map[string]weaponRecord)
	}
	if snapshot.Decoys == nil {
		snapshot.Decoys = make(map[string]decoyRecord)
	}
	if snapshot.Missiles == nil {
		snapshot.Missiles = make(map[string]missileRecord)
	}

	activeTargets := 0
	lockedCount := 0
	for _, target := range snapshot.Targets {
		if !target.Retired {
			activeTargets++
		}
	}
	for _, missile := range snapshot.Missiles {
		if missile.Lock.Active {
			lockedCount++
		}
	}
	cursor := snapshot.Cursor
	if cursor == len(snapshot.MissileOrder) {
		cursor = 0
	}

	b.cfg = snapshot.Config
	b.generation = snapshot.Generation
	b.revision = snapshot.Revision
	b.stats = snapshot.Stats
	b.targets = snapshot.Targets
	b.weapons = snapshot.Weapons
	b.decoys = snapshot.Decoys
	b.missiles = snapshot.Missiles
	b.targetOrder = snapshot.TargetOrder
	b.weaponOrder = snapshot.WeaponOrder
	b.weaponEquipOrder = snapshot.WeaponEquipOrder
	b.missileOrder = snapshot.MissileOrder
	b.recheckCursor = cursor
	b.activeTargets = activeTargets
	b.lockedCount = lockedCount
	return nil
}
