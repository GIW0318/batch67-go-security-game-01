package task

import (
	"encoding/json"
	"errors"
	"sync"
)

// errNotImplemented marks every operation whose behaviour still has to be
// supplied.
var errNotImplemented = errors.New("not implemented")

// Errors reported while registering mounts, sprinting, regenerating stamina
// and sweeping expired cooldowns.
var (
	ErrInvalidArgument    = errors.New("invalid argument")
	ErrMountExists        = errors.New("mount already exists")
	ErrMountMissing       = errors.New("mount not found")
	ErrMountRetired       = errors.New("mount is retired")
	ErrMountLimit         = errors.New("mount limit reached")
	ErrOwnerLimit         = errors.New("mount budget exhausted for this owner")
	ErrStamina            = errors.New("not enough stamina")
	ErrCoolingDown        = errors.New("mount is still cooling down")
	ErrGenerationBackward = errors.New("generation does not move forward")
	ErrBadSnapshot        = errors.New("malformed snapshot")
)

// Mount statuses kept by the ledger.
const (
	MountActive  = "active"
	MountRetired = "retired"
)

// MountConfig bounds one mount stamina ledger.
type MountConfig struct {
	MaxMounts         int    // live mounts, retired mounts excluded
	MaxStamina        int    // stamina one mount may hold
	SprintCost        int    // stamina consumed by one sprint
	SprintCooldown    uint64 // generations a mount stays cooling after a sprint
	RegenPerTick      int    // stamina restored by one regeneration tick
	MaxMountsPerOwner int    // default live mounts one owner may hold
	SweepBudget       int    // cooldown records inspected by one sweep pass
}

// MountRequest asks to register one mount.
type MountRequest struct {
	MountID   string
	OwnerID   string
	SpeciesID string
}

// Mount is the visible record of one registered mount.
type Mount struct {
	MountID       string
	OwnerID       string
	SpeciesID     string
	Stamina       int
	Status        string
	Sequence      uint64
	Generation    uint64
	CooldownUntil uint64
}

// Sprint is the visible record of one accepted sprint.
type Sprint struct {
	SprintID      string
	MountID       string
	OwnerID       string
	Cost          int
	StaminaAfter  int
	Sequence      uint64
	Generation    uint64
	CooldownUntil uint64
}

// CooldownRecord is the visible record of one pending cooldown.
type CooldownRecord struct {
	MountID    string
	ReadyAt    uint64
	Generation uint64
}

// SweepReport is the outcome of one bounded cooldown clearing pass.
type SweepReport struct {
	Examined   int
	Cleared    int
	Remaining  int
	BudgetLeft int
	Generation uint64
}

// MountStats counts the activity of one mount stamina ledger.
type MountStats struct {
	Mounts          int
	Sprints         int
	Cooldowns       int
	Registered      int64
	Sprinted        int64
	Regenerated     int64
	Retired         int64
	Swept           int64
	StaminaRestored int64
	Rejected        int64
	Generation      uint64
}

// mountRecord is one mount plus its private cooldown marker and sprint order.
type mountRecord struct {
	mount   Mount
	cooling bool
	sprints []string
}

// sprintRecord is one retained sprint plus its private ordering marker.
type sprintRecord struct {
	sprint Sprint
}

// MountStaminaLedger couples a stamina account table with a cooldown index
// over one shared generation, owner budget and sweep cursor.
type MountStaminaLedger struct {
	cfg           MountConfig
	mu            sync.Mutex
	generation    uint64
	mountSeq      uint64
	sprintSeq     uint64
	cursor        int
	mounts        map[string]*mountRecord
	sprints       map[string]*sprintRecord
	cooldowns     map[string]CooldownRecord
	cooldownOrder []string
	ownerLimit    map[string]int
	ownerUsage    map[string]int
	stats         MountStats
}

// NewMountStaminaLedger builds a usable, empty ledger with the given bounds.
// The ledger starts at generation 1.
func NewMountStaminaLedger(cfg MountConfig) *MountStaminaLedger {
	return &MountStaminaLedger{
		cfg:        cfg,
		generation: 1,
		mounts:     make(map[string]*mountRecord),
		sprints:    make(map[string]*sprintRecord),
		cooldowns:  make(map[string]CooldownRecord),
		ownerLimit: make(map[string]int),
		ownerUsage: make(map[string]int),
		stats:      MountStats{Generation: 1},
	}
}

// Config returns the bounds the ledger was built with.
func (l *MountStaminaLedger) Config() MountConfig {
	return l.cfg
}

// Configure replaces the bounds and advances the generation. Invalid bounds
// are rejected unchanged. Existing mounts, sprint records and cooldowns stay
// in place; a bound below the current usage never retires a record.
func (l *MountStaminaLedger) Configure(cfg MountConfig) error {
	return errNotImplemented
}

// Generation reports the current ledger generation.
func (l *MountStaminaLedger) Generation() uint64 {
	return l.generation
}

// AdvanceTo moves the ledger to a generation that is not earlier than the
// current one.
func (l *MountStaminaLedger) AdvanceTo(generation uint64) error {
	return errNotImplemented
}

// RotateGeneration advances the generation and returns the new value.
func (l *MountStaminaLedger) RotateGeneration() uint64 {
	return 0
}

// RegisterMount registers one mount at full stamina. Empty identifiers, a
// duplicate identifier, a full live mount table and an exhausted owner budget
// are rejected and change nothing.
func (l *MountStaminaLedger) RegisterMount(req MountRequest) (Mount, error) {
	return Mount{}, errNotImplemented
}

// Mount reports one retained mount, including a retired mount.
func (l *MountStaminaLedger) Mount(mountID string) (Mount, bool) {
	return Mount{}, false
}

// Mounts reports every retained mount in registration order.
func (l *MountStaminaLedger) Mounts() []Mount {
	return nil
}

// MountCount reports how many live mounts the ledger retains.
func (l *MountStaminaLedger) MountCount() int {
	return 0
}

// Sprint consumes stamina from one live mount and starts its cooldown. The
// stamina check, the stamina deduction, the cooldown write and the sprint
// record must be one atomic step: when several callers race on the same mount
// exactly one may spend the remaining stamina. Unknown, retired, cooling and
// under-stamina mounts are rejected and change nothing.
func (l *MountStaminaLedger) Sprint(mountID string) (Sprint, error) {
	return Sprint{}, errNotImplemented
}

// SprintRecord reports one retained sprint.
func (l *MountStaminaLedger) SprintRecord(sprintID string) (Sprint, bool) {
	return Sprint{}, false
}

// Sprints reports every retained sprint of one mount in sequence order.
func (l *MountStaminaLedger) Sprints(mountID string) []Sprint {
	return nil
}

// Stamina reports the current stamina of one mount.
func (l *MountStaminaLedger) Stamina(mountID string) int {
	return 0
}

// Regenerate restores stamina from the given number of ticks without passing
// the configured cap. Unknown, retired and non-positive requests are rejected
// and change nothing.
func (l *MountStaminaLedger) Regenerate(mountID string, ticks int) (Mount, error) {
	return Mount{}, errNotImplemented
}

// Cooldown reports the pending cooldown of one mount. A mount whose cooldown
// already ran out is not reported.
func (l *MountStaminaLedger) Cooldown(mountID string) (CooldownRecord, bool) {
	return CooldownRecord{}, false
}

// Cooling reports every pending cooldown ordered by readiness and identifier.
func (l *MountStaminaLedger) Cooling() []CooldownRecord {
	return nil
}

// ReadyMounts reports every live mount whose cooldown already ran out, ordered
// by identifier.
func (l *MountStaminaLedger) ReadyMounts() []Mount {
	return nil
}

// Sweep clears cooldown records whose readiness is at or before the current
// generation. One pass inspects at most SweepBudget pending records and
// resumes from the previous position.
func (l *MountStaminaLedger) Sweep() (SweepReport, error) {
	return SweepReport{}, errNotImplemented
}

// LastSweep reports the outcome of the latest clearing pass.
func (l *MountStaminaLedger) LastSweep() SweepReport {
	return SweepReport{}
}

// SetOwnerLimit overrides the live mount budget of one owner. Existing mounts
// are never retired; the new limit applies to later registrations.
func (l *MountStaminaLedger) SetOwnerLimit(ownerID string, limit int) error {
	return errNotImplemented
}

// OwnerUsage reports how many live mounts one owner holds.
func (l *MountStaminaLedger) OwnerUsage(ownerID string) int {
	return 0
}

// RetireMount retires one live mount, releases its owner budget and drops its
// pending cooldown. Retained sprint records stay readable.
func (l *MountStaminaLedger) RetireMount(mountID string) error {
	return errNotImplemented
}

// Stats reports the counters of the ledger.
func (l *MountStaminaLedger) Stats() MountStats {
	return l.stats
}

// Snapshot exports the whole ledger as opaque bytes.
func (l *MountStaminaLedger) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the whole ledger with one opaque snapshot atomically. A
// malformed, truncated or empty payload is rejected as a whole and leaves the
// current ledger untouched.
func (l *MountStaminaLedger) Restore(data []byte) error {
	return errNotImplemented
}

// mountSnapshot is the serialized form written by Snapshot. It stays
// unexported so callers cannot address the private cooldown order or cursor.
type mountSnapshot struct {
	Version    int
	Config     MountConfig
	Generation uint64
	MountSeq   uint64
	SprintSeq  uint64
	Cursor     int
	Mounts     []Mount
	Sprints    []Sprint
	Cooldowns  []CooldownRecord
	OwnerLimit map[string]int
	OwnerUsage map[string]int
	Stats      MountStats
}

// validMountConfig reports whether the bounds are usable.
func validMountConfig(cfg MountConfig) bool {
	return cfg.MaxMounts > 0 &&
		cfg.MaxStamina > 0 &&
		cfg.SprintCost > 0 &&
		cfg.SprintCooldown > 0 &&
		cfg.RegenPerTick > 0 &&
		cfg.MaxMountsPerOwner > 0 &&
		cfg.SweepBudget > 0
}

// marshalMountSnapshot encodes a snapshot.
func marshalMountSnapshot(snap mountSnapshot) ([]byte, error) {
	return json.Marshal(snap)
}
