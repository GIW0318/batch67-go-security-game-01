package task

import (
	"errors"
	"sync"
)

// errNotImplemented marks every operation whose behaviour still has to be
// supplied.
var errNotImplemented = errors.New("not implemented")

// Errors reported while registering and using skills.
var (
	ErrInvalidArgument = errors.New("invalid argument")
	ErrSkillNotFound   = errors.New("skill not found")
	ErrSkillExists     = errors.New("skill already registered")
	ErrSkillTableFull  = errors.New("skill table full")
	ErrNoCharge        = errors.New("no charge available")
	ErrTickRegression  = errors.New("ledger tick moved backwards")
	ErrBadSnapshot     = errors.New("malformed snapshot")
)

// CooldownConfig bounds one cooldown ledger.
type CooldownConfig struct {
	MaxSkills    int
	MaxCharges   int
	RegenTicks   uint64
	MaxScanSteps int
}

// SkillSpec registers one skill with its own charge and recovery profile.
type SkillSpec struct {
	SkillID    string
	MaxCharges int
	RegenTicks uint64
}

// SkillStatus reports the externally visible state of one skill.
type SkillStatus struct {
	SkillID        string
	MaxCharges     int
	Charges        int
	RegenTicks     uint64
	Ready          bool
	NextChargeTick uint64
}

// CooldownStats counts the activity of one ledger.
type CooldownStats struct {
	NowTick              uint64
	Generation           uint64
	Skills               int
	Uses                 int
	Recharged            int
	RejectedUses         int
	ReadyChecks          int
	LastReadyComparisons int
}

// SkillCooldownLedger keeps skill charges and their recovery cursors.
type SkillCooldownLedger struct {
	cfg        CooldownConfig
	mu         sync.Mutex
	nowTick    uint64
	generation uint64
	skills     map[string]*cooldownSkill
	stats      CooldownStats
}

// cooldownSkill is one registered skill and its recovery cursor.
type cooldownSkill struct {
	spec          SkillSpec
	charges       int
	lastRegenTick uint64
}

// NewSkillCooldownLedger builds an empty ledger with the given bounds.
func NewSkillCooldownLedger(cfg CooldownConfig) *SkillCooldownLedger {
	return &SkillCooldownLedger{
		cfg:        cfg,
		generation: 1,
		skills:     make(map[string]*cooldownSkill),
	}
}

// Config returns the bounds the ledger was built with.
func (l *SkillCooldownLedger) Config() CooldownConfig {
	return l.cfg
}

// Configure replaces the bounds of the ledger.
func (l *SkillCooldownLedger) Configure(cfg CooldownConfig) error {
	return errNotImplemented
}

// NowTick returns the current ledger tick.
func (l *SkillCooldownLedger) NowTick() uint64 {
	return l.nowTick
}

// AdvanceTo moves the ledger clock forward to tick.
func (l *SkillCooldownLedger) AdvanceTo(tick uint64) error {
	return errNotImplemented
}

// RegisterSkill adds one skill to the ledger.
func (l *SkillCooldownLedger) RegisterSkill(spec SkillSpec) error {
	return errNotImplemented
}

// RemoveSkill removes one skill from the ledger.
func (l *SkillCooldownLedger) RemoveSkill(skillID string) error {
	return errNotImplemented
}

// Use consumes one charge of a skill.
func (l *SkillCooldownLedger) Use(skillID string) (SkillStatus, error) {
	return SkillStatus{}, errNotImplemented
}

// Ready settles recovery up to the current tick and reports availability.
func (l *SkillCooldownLedger) Ready(skillID string) (SkillStatus, error) {
	return SkillStatus{}, errNotImplemented
}

// Lookup reports the stored state of one skill.
func (l *SkillCooldownLedger) Lookup(skillID string) (SkillStatus, bool) {
	return SkillStatus{}, false
}

// Stats reports the counters of the ledger.
func (l *SkillCooldownLedger) Stats() CooldownStats {
	return l.stats
}

// Generation returns the current ledger generation.
func (l *SkillCooldownLedger) Generation() uint64 {
	return l.generation
}

// Snapshot exports the ledger as opaque bytes.
func (l *SkillCooldownLedger) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the ledger state from opaque bytes.
func (l *SkillCooldownLedger) Restore(data []byte) error {
	return errNotImplemented
}
