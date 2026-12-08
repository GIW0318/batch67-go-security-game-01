// Package verify contains an independent stepwise oracle and the runtime
// acceptance harness for the critical-hit entropy resolver. The oracle is
// written from the task contract alone and re-derives every outcome one
// event at a time; it does not share production state or code paths.
package verify

import (
	"strconv"
	"strings"

	impl "gsb/batch67-go-game-dev-19"
)

// OracleTarget is the oracle's target record.
type OracleTarget struct {
	Immune bool
}

// OracleSession is the per-attacker/per-skill window.
type OracleSession struct {
	LastSeq      int
	CritSegments int
	Resolved     map[string]impl.CritResult
}

// OracleAttacker holds the per-attacker entropy and pity carry-over.
type OracleAttacker struct {
	Entropy int
	Pity    int
	Skills  map[string]*OracleSession
}

// Oracle is a hand-written stepwise reference model of the correct contract.
type Oracle struct {
	Cfg       impl.CritConfig
	Attackers map[string]*OracleAttacker
	Targets   map[string]*OracleTarget
	Counters  impl.CritStats
	Steps     uint64
}

// NewOracle builds an oracle with the same normalized rule set.
func NewOracle(cfg impl.CritConfig) *Oracle {
	return &Oracle{
		Cfg:       NormalizeConfig(cfg),
		Attackers: map[string]*OracleAttacker{},
		Targets:   map[string]*OracleTarget{},
		Counters:  impl.CritStats{},
	}
}

// NormalizeConfig applies the contract's configuration clamping rules.
func NormalizeConfig(cfg impl.CritConfig) impl.CritConfig {
	cfg.MaxBaseRatePercent = nonNegative(cfg.MaxBaseRatePercent)
	cfg.BaseRatePercent = clampInt(cfg.BaseRatePercent, 0, cfg.MaxBaseRatePercent)
	cfg.EntropyStep = nonNegative(cfg.EntropyStep)
	cfg.MaxEntropy = nonNegative(cfg.MaxEntropy)
	cfg.PityCount = nonNegative(cfg.PityCount)
	cfg.CritBonusPercent = nonNegative(cfg.CritBonusPercent)
	cfg.CritBonusCapPercent = nonNegative(cfg.CritBonusCapPercent)
	cfg.MaxCritSegmentsPerSkill = nonNegative(cfg.MaxCritSegmentsPerSkill)
	return cfg
}

func clampInt(value, low, high int) int {
	if value < low {
		return low
	}
	if value > high {
		return high
	}
	return value
}

func nonNegative(value int) int {
	if value < 0 {
		return 0
	}
	return value
}

func blankID(id string) bool { return strings.TrimSpace(id) == "" }

func oracleKey(target string, seq int) string {
	return target + "\x00" + strconv.Itoa(seq)
}

// RegisterAttacker mirrors the production registration contract.
func (o *Oracle) RegisterAttacker(id string) error {
	if blankID(id) {
		return impl.ErrInvalidRequest
	}
	if _, exists := o.Attackers[id]; exists {
		return impl.ErrAttackerExists
	}
	o.Attackers[id] = &OracleAttacker{Skills: map[string]*OracleSession{}}
	return nil
}

// RegisterTarget mirrors the production registration contract.
func (o *Oracle) RegisterTarget(id string, immune bool) error {
	if blankID(id) {
		return impl.ErrInvalidRequest
	}
	if _, exists := o.Targets[id]; exists {
		return impl.ErrTargetExists
	}
	o.Targets[id] = &OracleTarget{Immune: immune}
	return nil
}

// SetTargetImmune mirrors the production toggle contract.
func (o *Oracle) SetTargetImmune(id string, immune bool) error {
	if blankID(id) {
		return impl.ErrInvalidRequest
	}
	target, ok := o.Targets[id]
	if !ok {
		return impl.ErrTargetUnknown
	}
	target.Immune = immune
	return nil
}

// EndSkill mirrors the production session close and carry-over rules.
func (o *Oracle) EndSkill(attackerID, skill string) (int, error) {
	if blankID(attackerID) {
		return 0, impl.ErrInvalidRequest
	}
	attacker, ok := o.Attackers[attackerID]
	if !ok {
		return 0, impl.ErrAttackerUnknown
	}
	if blankID(skill) {
		return 0, impl.ErrInvalidRequest
	}
	session := attacker.Skills[skill]
	if session == nil {
		return 0, nil
	}
	count := session.CritSegments
	delete(attacker.Skills, skill)
	o.Counters.Skills++
	return count, nil
}

// EntropyOf mirrors the production getter.
func (o *Oracle) EntropyOf(id string) (int, error) {
	attacker, ok := o.Attackers[id]
	if !ok {
		return 0, impl.ErrAttackerUnknown
	}
	return attacker.Entropy, nil
}

// PityOf mirrors the production getter.
func (o *Oracle) PityOf(id string) (int, error) {
	attacker, ok := o.Attackers[id]
	if !ok {
		return 0, impl.ErrAttackerUnknown
	}
	return attacker.Pity, nil
}

// Stats returns the oracle counters.
func (o *Oracle) Stats() impl.CritStats { return o.Counters }

// Strike is the stepwise reference resolution for one segment.
func (o *Oracle) Strike(hit impl.CritHit) (impl.CritResult, error) {
	if !identityValid(hit) || hit.BaseDamage <= 0 {
		o.Counters.Rejected++
		return impl.CritResult{}, impl.ErrInvalidRequest
	}
	attacker, ok := o.Attackers[hit.Attacker]
	if !ok {
		o.Counters.Rejected++
		return impl.CritResult{}, impl.ErrAttackerUnknown
	}
	target, ok := o.Targets[hit.Target]
	if !ok {
		o.Counters.Rejected++
		return impl.CritResult{}, impl.ErrTargetUnknown
	}

	session := attacker.Skills[hit.Skill]
	if session == nil {
		session = &OracleSession{Resolved: map[string]impl.CritResult{}}
		attacker.Skills[hit.Skill] = session
	}

	key := oracleKey(hit.Target, hit.HitSeq)
	if cached, repeated := session.Resolved[key]; repeated {
		o.Counters.Duplicates++
		return cached, nil
	}

	if hit.HitSeq <= session.LastSeq {
		o.Counters.Rejected++
		return impl.CritResult{}, impl.ErrHitOrder
	}
	session.LastSeq = hit.HitSeq

	o.Steps++
	roll := OracleRoll(hit)
	rate := saturatingAdd(o.Cfg.BaseRatePercent, attacker.Entropy)
	if rate > 100 {
		rate = 100
	}
	forced := o.Cfg.PityCount > 0 && attacker.Pity >= o.Cfg.PityCount
	isCrit := forced || roll < rate
	o.Steps++

	capped := false
	bonus := 0
	if isCrit {
		if session.CritSegments < o.Cfg.MaxCritSegmentsPerSkill {
			session.CritSegments++
			bonusPct := o.Cfg.CritBonusPercent
			if o.Cfg.CritBonusCapPercent < bonusPct {
				bonusPct = o.Cfg.CritBonusCapPercent
			}
			bonus = percentOfBase(hit.BaseDamage, bonusPct)
		} else {
			capped = true
		}
	}
	immune := target.Immune
	if immune {
		bonus = 0
	}
	damage := saturatingAdd(hit.BaseDamage, bonus)

	if isCrit {
		attacker.Entropy = 0
		attacker.Pity = 0
		o.Counters.Crits++
		if forced {
			o.Counters.Forced++
		}
	} else {
		attacker.Pity++
		entropy := saturatingAdd(attacker.Entropy, o.Cfg.EntropyStep)
		if entropy > o.Cfg.MaxEntropy {
			entropy = o.Cfg.MaxEntropy
		}
		attacker.Entropy = entropy
		o.Counters.NonCrits++
	}
	o.Counters.Strikes++
	if immune {
		o.Counters.Immune++
	}

	result := impl.CritResult{
		Crit:    isCrit,
		Damage:  damage,
		Bonus:   bonus,
		Entropy: attacker.Entropy,
		Pity:    attacker.Pity,
		Forced:  forced,
		Capped:  capped,
		Immune:  immune,
	}
	session.Resolved[key] = result
	return result, nil
}

func identityValid(hit impl.CritHit) bool {
	return !blankID(hit.Attacker) && !blankID(hit.Target) && !blankID(hit.Skill) && hit.HitSeq > 0
}

func saturatingAdd(left, right int) int {
	const maxInt = int(^uint(0) >> 1)
	if right <= 0 {
		return left
	}
	if left > maxInt-right {
		return maxInt
	}
	return left + right
}

func percentOfBase(base, percent int) int {
	if base <= 0 || percent <= 0 {
		return 0
	}
	b := uint64(base)
	p := uint64(percent)
	if p > (1<<64-1)/b {
		return int(^uint(0) >> 1)
	}
	bonus := b * p / 100
	maxInt := uint64(^uint(0) >> 1)
	if bonus > maxInt {
		return int(maxInt)
	}
	return int(bonus)
}

// OracleRoll is the oracle's own deterministic 0..99 derivation. It uses the
// same documented FNV-1a + splitmix construction as the production stream so
// roll-level behavior is independently re-derived rather than borrowed.
func OracleRoll(hit impl.CritHit) int {
	const (
		offset uint64 = 1469598103934665603
		prime  uint64 = 1099511628211
	)
	hash := offset
	feed := func(b byte) {
		hash ^= uint64(b)
		hash *= prime
	}
	feedString := func(value string) {
		for i := 0; i < len(value); i++ {
			feed(value[i])
		}
		feed(0)
	}
	feedString("gsb-critical-hit-entropy/v1")
	feedString(hit.Attacker)
	feedString(hit.Target)
	feedString(hit.Skill)
	seq := uint64(hit.HitSeq)
	for shift := 0; shift < 8; shift++ {
		feed(byte(seq >> (8 * shift)))
	}
	mixed := hash + 0x9e3779b97f4a7c15
	mixed = (mixed ^ (mixed >> 30)) * 0xbf58476d1ce4e5b9
	mixed = (mixed ^ (mixed >> 27)) * 0x94d049bb133111eb
	mixed ^= mixed >> 31
	return int(mixed % 100)
}
