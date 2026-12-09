package task

import (
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"sync"
)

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

// cooldownSkill is one registered skill and its recovery cursor.
//
// nextChargeTick is the absolute ledger tick at which the next whole recovery
// interval completes. It is zero exactly while the skill is at its charge cap
// with nothing pending. The cursor belongs to the skill, so skills with
// different recovery intervals never share a timeline.
type cooldownSkill struct {
	skillID        string
	maxCharges     int
	regenTicks     uint64
	charges        int
	nextChargeTick uint64
}

const (
	snapshotMagic   = "gsb/skill-cooldown-ledger"
	snapshotVersion = 1
)

// snapshotRecord is the opaque checkpoint form of one skill.
type snapshotRecord struct {
	SkillID        string `json:"skill_id"`
	MaxCharges     int    `json:"max_charges"`
	RegenTicks     uint64 `json:"regen_ticks"`
	Charges        int    `json:"charges"`
	NextChargeTick uint64 `json:"next_charge_tick"`
}

// snapshotEnvelope is the complete checkpoint of one ledger generation.
type snapshotEnvelope struct {
	Magic      string           `json:"magic"`
	Version    int              `json:"version"`
	Config     CooldownConfig   `json:"config"`
	Generation uint64           `json:"generation"`
	Tick       uint64           `json:"tick"`
	Stats      CooldownStats    `json:"stats"`
	Skills     []snapshotRecord `json:"skills"`
}

// SkillCooldownLedger keeps skill charges and their recovery cursors.
//
// skills is kept sorted by SkillID. Ready, Use and Lookup locate one record
// with a binary search that counts every entry comparison: this midpoint
// loop probes at most floor(log2(n))+1 entries, i.e. 14 at n == 8192, well
// inside the 32-step budget, and never scans the whole table.
type SkillCooldownLedger struct {
	cfg        CooldownConfig
	mu         sync.Mutex
	nowTick    uint64
	generation uint64
	skills     []*cooldownSkill
	stats      CooldownStats
}

// NewSkillCooldownLedger builds an empty ledger with the given bounds.
func NewSkillCooldownLedger(cfg CooldownConfig) *SkillCooldownLedger {
	return &SkillCooldownLedger{
		cfg:        cfg,
		generation: 1,
		skills:     make([]*cooldownSkill, 0),
		stats: CooldownStats{
			Generation: 1,
		},
	}
}

// Config returns the bounds the ledger was built with.
func (l *SkillCooldownLedger) Config() CooldownConfig {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.cfg
}

// Configure replaces the bounds of the ledger. A rejected configuration
// leaves the current bounds untouched.
func (l *SkillCooldownLedger) Configure(cfg CooldownConfig) error {
	if !validConfig(cfg) {
		return ErrInvalidArgument
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.cfg = cfg
	return nil
}

func validConfig(cfg CooldownConfig) bool {
	return cfg.MaxSkills > 0 && cfg.MaxCharges > 0 && cfg.RegenTicks != 0 && cfg.MaxScanSteps > 0
}

// NowTick returns the current ledger tick.
func (l *SkillCooldownLedger) NowTick() uint64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.nowTick
}

// AdvanceTo moves the ledger clock forward to tick.
func (l *SkillCooldownLedger) AdvanceTo(tick uint64) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if tick < l.nowTick {
		return ErrTickRegression
	}
	l.nowTick = tick
	l.stats.NowTick = tick
	return nil
}

// findLocked binary-searches the sorted skill table. It returns the record
// index and the number of entry comparisons performed. When exists is false
// the index is the insertion position. The caller must hold l.mu.
func (l *SkillCooldownLedger) findLocked(skillID string) (int, int, bool) {
	lo, hi := 0, len(l.skills)
	comparisons := 0
	for lo < hi {
		mid := lo + (hi-lo)/2
		comparisons++
		current := l.skills[mid].skillID
		if current == skillID {
			return mid, comparisons, true
		}
		if current < skillID {
			lo = mid + 1
		} else {
			hi = mid
		}
	}
	return lo, comparisons, false
}

// settleLocked grants every recovery interval that has fully elapsed by the
// current clock, advancing the per-skill cursor one interval at a time and
// stopping at the charge cap. The caller must hold l.mu.
func (l *SkillCooldownLedger) settleLocked(skill *cooldownSkill) {
	now := l.nowTick
	for skill.charges < skill.maxCharges && skill.nextChargeTick != 0 && now >= skill.nextChargeTick {
		skill.charges++
		l.stats.Recharged++
		skill.nextChargeTick += skill.regenTicks
		if skill.charges >= skill.maxCharges {
			skill.charges = skill.maxCharges
			skill.nextChargeTick = 0
			return
		}
	}
}

// statusOf builds the externally visible status from the stored record.
func statusOf(skill *cooldownSkill) SkillStatus {
	status := SkillStatus{
		SkillID:    skill.skillID,
		MaxCharges: skill.maxCharges,
		Charges:    skill.charges,
		RegenTicks: skill.regenTicks,
		Ready:      skill.charges > 0,
	}
	if skill.charges < skill.maxCharges {
		status.NextChargeTick = skill.nextChargeTick
	}
	return status
}

// RegisterSkill adds one skill to the ledger. Every validation failure leaves
// the existing ledger unchanged.
func (l *SkillCooldownLedger) RegisterSkill(spec SkillSpec) error {
	if strings.TrimSpace(spec.SkillID) == "" {
		return ErrInvalidArgument
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	if spec.MaxCharges <= 0 || spec.MaxCharges > l.cfg.MaxCharges {
		return ErrInvalidArgument
	}
	regenTicks := spec.RegenTicks
	if regenTicks == 0 {
		regenTicks = l.cfg.RegenTicks
	}
	if regenTicks == 0 {
		return ErrInvalidArgument
	}

	index, _, exists := l.findLocked(spec.SkillID)
	if exists {
		return ErrSkillExists
	}
	if len(l.skills) >= l.cfg.MaxSkills {
		return ErrSkillTableFull
	}

	skill := &cooldownSkill{
		skillID:    spec.SkillID,
		maxCharges: spec.MaxCharges,
		regenTicks: regenTicks,
		charges:    spec.MaxCharges,
	}
	l.skills = append(l.skills, nil)
	copy(l.skills[index+1:], l.skills[index:])
	l.skills[index] = skill
	l.stats.Skills = len(l.skills)
	return nil
}

// RemoveSkill removes one skill from the ledger.
func (l *SkillCooldownLedger) RemoveSkill(skillID string) error {
	l.mu.Lock()
	defer l.mu.Unlock()

	index, _, exists := l.findLocked(skillID)
	if !exists {
		return ErrSkillNotFound
	}
	copy(l.skills[index:], l.skills[index+1:])
	last := len(l.skills) - 1
	l.skills[last] = nil
	l.skills = l.skills[:last]
	l.stats.Skills = len(l.skills)
	return nil
}

// Use consumes one charge of a skill. Recovery is settled to the current tick
// first, and the availability check plus deduction happen in one critical
// section, so concurrent uses of the same skill can never exceed the charges
// that were available.
func (l *SkillCooldownLedger) Use(skillID string) (SkillStatus, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	index, _, exists := l.findLocked(skillID)
	if !exists {
		l.stats.RejectedUses++
		return SkillStatus{}, ErrSkillNotFound
	}

	skill := l.skills[index]
	l.settleLocked(skill)
	if skill.charges <= 0 {
		l.stats.RejectedUses++
		return SkillStatus{}, ErrNoCharge
	}

	skill.charges--
	l.stats.Uses++
	if skill.charges < skill.maxCharges && skill.nextChargeTick == 0 {
		skill.nextChargeTick = l.nowTick + skill.regenTicks
	}
	return statusOf(skill), nil
}

// Ready settles recovery up to the current tick and reports availability.
func (l *SkillCooldownLedger) Ready(skillID string) (SkillStatus, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	index, comparisons, exists := l.findLocked(skillID)
	l.stats.ReadyChecks++
	l.stats.LastReadyComparisons = comparisons
	if !exists {
		return SkillStatus{}, ErrSkillNotFound
	}

	skill := l.skills[index]
	l.settleLocked(skill)
	return statusOf(skill), nil
}

// Lookup reports the stored state of one skill without settling recovery.
func (l *SkillCooldownLedger) Lookup(skillID string) (SkillStatus, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()

	index, _, exists := l.findLocked(skillID)
	if !exists {
		return SkillStatus{}, false
	}
	return statusOf(l.skills[index]), true
}

// Stats reports the counters of the ledger.
func (l *SkillCooldownLedger) Stats() CooldownStats {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.stats
}

// Generation returns the current ledger generation.
func (l *SkillCooldownLedger) Generation() uint64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.generation
}

// Snapshot exports the ledger as opaque bytes.
func (l *SkillCooldownLedger) Snapshot() ([]byte, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	envelope := snapshotEnvelope{
		Magic:      snapshotMagic,
		Version:    snapshotVersion,
		Config:     l.cfg,
		Generation: l.generation,
		Tick:       l.nowTick,
		Stats:      l.stats,
		Skills:     make([]snapshotRecord, 0, len(l.skills)),
	}
	for _, skill := range l.skills {
		envelope.Skills = append(envelope.Skills, snapshotRecord{
			SkillID:        skill.skillID,
			MaxCharges:     skill.maxCharges,
			RegenTicks:     skill.regenTicks,
			Charges:        skill.charges,
			NextChargeTick: skill.nextChargeTick,
		})
	}
	data, err := json.Marshal(envelope)
	if err != nil {
		return nil, ErrBadSnapshot
	}
	return data, nil
}

// Restore replaces the ledger state from opaque bytes.
//
// The whole archive is parsed and validated into fresh records before the
// live ledger is swapped. Any empty, truncated, unparseable or internally
// inconsistent content returns ErrBadSnapshot and leaves the existing skills,
// clock and counters exactly as they were. A successful handover advances the
// generation by at least one.
func (l *SkillCooldownLedger) Restore(data []byte) error {
	var envelope snapshotEnvelope
	if len(data) == 0 {
		return ErrBadSnapshot
	}
	if err := json.Unmarshal(data, &envelope); err != nil {
		return ErrBadSnapshot
	}
	if envelope.Magic != snapshotMagic || envelope.Version != snapshotVersion {
		return ErrBadSnapshot
	}
	if !validStats(envelope.Stats) || envelope.Stats.Skills != len(envelope.Skills) {
		return ErrBadSnapshot
	}

	restored := make([]*cooldownSkill, 0, len(envelope.Skills))
	seen := make(map[string]struct{}, len(envelope.Skills))
	for _, record := range envelope.Skills {
		if strings.TrimSpace(record.SkillID) == "" {
			return ErrBadSnapshot
		}
		if _, duplicated := seen[record.SkillID]; duplicated {
			return ErrBadSnapshot
		}
		seen[record.SkillID] = struct{}{}
		if record.MaxCharges <= 0 || record.RegenTicks == 0 {
			return ErrBadSnapshot
		}
		if record.Charges < 0 || record.Charges > record.MaxCharges {
			return ErrBadSnapshot
		}
		switch {
		case record.Charges >= record.MaxCharges && record.NextChargeTick != 0:
			return ErrBadSnapshot
		case record.Charges < record.MaxCharges && record.NextChargeTick == 0:
			return ErrBadSnapshot
		}
		restored = append(restored, &cooldownSkill{
			skillID:        record.SkillID,
			maxCharges:     record.MaxCharges,
			regenTicks:     record.RegenTicks,
			charges:        record.Charges,
			nextChargeTick: record.NextChargeTick,
		})
	}
	sort.Slice(restored, func(i, j int) bool {
		return restored[i].skillID < restored[j].skillID
	})

	l.mu.Lock()
	defer l.mu.Unlock()

	nextGeneration := envelope.Generation + 1
	if l.generation >= nextGeneration {
		nextGeneration = l.generation + 1
	}

	l.skills = restored
	l.nowTick = envelope.Tick
	l.generation = nextGeneration
	l.stats = envelope.Stats
	l.stats.NowTick = envelope.Tick
	l.stats.Generation = nextGeneration
	l.stats.Skills = len(restored)
	return nil
}

func validStats(stats CooldownStats) bool {
	return stats.Uses >= 0 && stats.Recharged >= 0 && stats.RejectedUses >= 0 &&
		stats.ReadyChecks >= 0 && stats.LastReadyComparisons >= 0
}
