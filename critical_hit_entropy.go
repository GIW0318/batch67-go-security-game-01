package task

import "errors"

var errNotImplemented = errors.New("not implemented")

// Errors reported while registering combatants, resolving strikes and
// restoring entropy state.
var (
	ErrInvalidRequest  = errors.New("invalid request")
	ErrAttackerExists  = errors.New("attacker already registered")
	ErrAttackerUnknown = errors.New("attacker unknown")
	ErrTargetExists    = errors.New("target already registered")
	ErrTargetUnknown   = errors.New("target unknown")
	ErrHitOrder        = errors.New("hit sequence out of order")
	ErrBadSnapshot     = errors.New("malformed critical snapshot")
)

// CritConfig carries the base rate, the entropy compensation, the pity count
// and the critical bonus ceilings of one combat rule.
type CritConfig struct {
	BaseRatePercent         int
	MaxBaseRatePercent      int
	EntropyStep             int
	MaxEntropy              int
	PityCount               int
	CritBonusPercent        int
	CritBonusCapPercent     int
	MaxCritSegmentsPerSkill int
}

// CritHit is one damage segment that asks for a critical resolution.
type CritHit struct {
	Attacker   string
	Target     string
	Skill      string
	HitSeq     int
	BaseDamage int
}

// CritResult is the outcome of one critical resolution.
type CritResult struct {
	Crit    bool
	Damage  int
	Bonus   int
	Entropy int
	Pity    int
	Forced  bool
	Capped  bool
	Immune  bool
}

// CritStats reports accepted and rejected strikes.
type CritStats struct {
	Strikes    int
	Crits      int
	NonCrits   int
	Forced     int
	Immune     int
	Rejected   int
	Duplicates int
	Skills     int
}

// CriticalHitEntropy owns per-attacker entropy, pity counters, skill segment
// counts and the deterministic critical stream.
type CriticalHitEntropy struct{}

// NewCriticalHitEntropy builds an empty resolver with the given ceilings.
func NewCriticalHitEntropy(cfg CritConfig) *CriticalHitEntropy {
	return &CriticalHitEntropy{}
}

// Config returns the ceilings the resolver was built with.
func (r *CriticalHitEntropy) Config() CritConfig {
	return CritConfig{}
}

// RegisterAttacker adds one attacker with zero entropy and pity.
func (r *CriticalHitEntropy) RegisterAttacker(attackerID string) error {
	return errNotImplemented
}

// RegisterTarget adds one target and its critical immunity flag.
func (r *CriticalHitEntropy) RegisterTarget(targetID string, immune bool) error {
	return errNotImplemented
}

// SetTargetImmune toggles the critical immunity of one registered target.
func (r *CriticalHitEntropy) SetTargetImmune(targetID string, immune bool) error {
	return errNotImplemented
}

// Strike resolves one hit segment, updates entropy and pity, and writes the
// resulting damage in the same step.
func (r *CriticalHitEntropy) Strike(hit CritHit) (CritResult, error) {
	return CritResult{}, errNotImplemented
}

// EndSkill closes one skill session and returns the number of critical
// segments it produced.
func (r *CriticalHitEntropy) EndSkill(attackerID, skill string) (int, error) {
	return 0, errNotImplemented
}

// EntropyOf returns the current entropy compensation of one attacker.
func (r *CriticalHitEntropy) EntropyOf(attackerID string) (int, error) {
	return 0, errNotImplemented
}

// PityOf returns the current consecutive non-critical count of one attacker.
func (r *CriticalHitEntropy) PityOf(attackerID string) (int, error) {
	return 0, errNotImplemented
}

// RollValue returns the deterministic roll in the range zero to ninety-nine
// for one hit.
func (r *CriticalHitEntropy) RollValue(hit CritHit) (int, error) {
	return 0, errNotImplemented
}

// Stats reports the critical resolution counters.
func (r *CriticalHitEntropy) Stats() CritStats {
	return CritStats{}
}

// Snapshot exports attacker entropy, pity, segment counts and resolved hits.
func (r *CriticalHitEntropy) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the whole resolver state from a snapshot.
func (r *CriticalHitEntropy) Restore(data []byte) error {
	return errNotImplemented
}
