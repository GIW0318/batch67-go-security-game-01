package task

import (
	"encoding/json"
	"errors"
	"sort"
	"strconv"
	"strings"
	"sync"
)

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

const (
	snapshotMagic   = "gsb-critical-hit-entropy"
	snapshotVersion = 1
	rollModulus     = 100
	hardRateCeiling = 100

	// Each distinct accepted segment judgment is metered as exactly two
	// constant runtime phases: deterministic roll/rate derivation and the
	// single state commit. Replays and rejected requests cost zero steps.
	stepRollPhase   uint64 = 1
	stepCommitPhase uint64 = 1
)

const maxInt = int(^uint(0) >> 1)

type targetRecord struct {
	immune bool
}

// skillSession is the per-attacker, per-skill segment window. Entropy and
// pity live on the attacker record so they survive skill switches and
// EndSkill; only the monotonic sequence cursor, the per-skill critical
// segment budget and the idempotent resolved-hit cache live here.
type skillSession struct {
	lastSeq      int
	critSegments int
	resolved     map[string]CritResult
}

type attackerRecord struct {
	entropy int
	pity    int
	skills  map[string]*skillSession
}

// CriticalHitEntropy owns per-attacker entropy, pity counters, skill segment
// counts and the deterministic critical stream.
type CriticalHitEntropy struct {
	mu        sync.Mutex
	cfg       CritConfig
	attackers map[string]*attackerRecord
	targets   map[string]*targetRecord
	stats     CritStats
	steps     uint64
}

// NewCriticalHitEntropy builds an empty resolver with the given ceilings.
func NewCriticalHitEntropy(cfg CritConfig) *CriticalHitEntropy {
	return &CriticalHitEntropy{
		cfg:       normalizeConfig(cfg),
		attackers: make(map[string]*attackerRecord),
		targets:   make(map[string]*targetRecord),
	}
}

// Config returns the ceilings the resolver was built with, normalized to the
// valid ranges.
func (r *CriticalHitEntropy) Config() CritConfig {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.cfg
}

// StepTraceCount returns the cumulative runtime phase-step meter. Every
// distinct accepted segment contributes exactly two constant steps; duplicate
// replays and rejected requests contribute none. The meter is a runtime
// observation hook; all state remains deterministically derivable from the
// accepted event stream.
func (r *CriticalHitEntropy) StepTraceCount() uint64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.steps
}

// RegisterAttacker adds one attacker with zero entropy and pity.
func (r *CriticalHitEntropy) RegisterAttacker(attackerID string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if isBlankID(attackerID) {
		return ErrInvalidRequest
	}
	if _, exists := r.attackers[attackerID]; exists {
		return ErrAttackerExists
	}
	r.attackers[attackerID] = &attackerRecord{skills: make(map[string]*skillSession)}
	return nil
}

// RegisterTarget adds one target and its critical immunity flag.
func (r *CriticalHitEntropy) RegisterTarget(targetID string, immune bool) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if isBlankID(targetID) {
		return ErrInvalidRequest
	}
	if _, exists := r.targets[targetID]; exists {
		return ErrTargetExists
	}
	r.targets[targetID] = &targetRecord{immune: immune}
	return nil
}

// SetTargetImmune toggles the critical immunity of one registered target.
func (r *CriticalHitEntropy) SetTargetImmune(targetID string, immune bool) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if isBlankID(targetID) {
		return ErrInvalidRequest
	}
	target, ok := r.targets[targetID]
	if !ok {
		return ErrTargetUnknown
	}
	target.immune = immune
	return nil
}

// Strike resolves one hit segment, updates entropy and pity, and writes the
// resulting damage in the same step.
func (r *CriticalHitEntropy) Strike(hit CritHit) (CritResult, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	if !validHitIdentity(hit) || hit.BaseDamage <= 0 {
		r.stats.Rejected++
		return CritResult{}, ErrInvalidRequest
	}
	attacker, ok := r.attackers[hit.Attacker]
	if !ok {
		r.stats.Rejected++
		return CritResult{}, ErrAttackerUnknown
	}
	target, ok := r.targets[hit.Target]
	if !ok {
		r.stats.Rejected++
		return CritResult{}, ErrTargetUnknown
	}

	session := attacker.skills[hit.Skill]
	if session == nil {
		session = &skillSession{resolved: make(map[string]CritResult)}
		attacker.skills[hit.Skill] = session
	}

	// An exact replay of an already resolved segment is idempotent: return
	// the recorded outcome and count a duplicate instead of re-rolling or
	// advancing entropy/pity a second time.
	dedupKey := resolvedKey(hit.Target, hit.HitSeq)
	if cached, repeated := session.resolved[dedupKey]; repeated {
		r.stats.Duplicates++
		return cached, nil
	}

	// Hit sequences are monotonic inside one attacker/skill session. The
	// replay check runs first so a retried latest segment is cached rather
	// than reported as an order violation.
	if hit.HitSeq <= session.lastSeq {
		r.stats.Rejected++
		return CritResult{}, ErrHitOrder
	}
	session.lastSeq = hit.HitSeq

	// Constant phase 1: deterministic roll plus the cached entropy/pity
	// derivation. Both counters are incremental caches of a deterministic
	// per-event transition, never a substitute for the derivation.
	r.steps += stepRollPhase
	roll := deterministicRoll(hit)
	effectiveRate := saturatingAdd(r.cfg.BaseRatePercent, attacker.entropy)
	if effectiveRate > hardRateCeiling {
		effectiveRate = hardRateCeiling
	}
	forced := r.cfg.PityCount > 0 && attacker.pity >= r.cfg.PityCount
	isCrit := forced || roll < effectiveRate

	// Constant phase 2: segment budget, bonus ceiling, immunity and the
	// single entropy/pity commit. All branches are O(1) with no rescan.
	r.steps += stepCommitPhase

	capped := false
	bonus := 0
	if isCrit {
		if session.critSegments < r.cfg.MaxCritSegmentsPerSkill {
			session.critSegments++
			bonusPercent := r.cfg.CritBonusPercent
			if r.cfg.CritBonusCapPercent < bonusPercent {
				bonusPercent = r.cfg.CritBonusCapPercent
			}
			bonus = percentOfBase(hit.BaseDamage, bonusPercent)
		} else {
			// The roll still resolves as a critical judgment, but this
			// segment is past the per-skill budget and receives no bonus.
			capped = true
		}
	}

	// Critical immunity removes only the bonus damage; the judgment and the
	// normal entropy/pity state transition still run.
	if target.immune {
		bonus = 0
	}
	damage := saturatingAdd(hit.BaseDamage, bonus)

	if isCrit {
		attacker.entropy = 0
		attacker.pity = 0
		r.stats.Crits++
		if forced {
			r.stats.Forced++
		}
	} else {
		attacker.pity++
		entropy := saturatingAdd(attacker.entropy, r.cfg.EntropyStep)
		if entropy > r.cfg.MaxEntropy {
			entropy = r.cfg.MaxEntropy
		}
		attacker.entropy = entropy
		r.stats.NonCrits++
	}
	r.stats.Strikes++
	if target.immune {
		r.stats.Immune++
	}

	result := CritResult{
		Crit:    isCrit,
		Damage:  damage,
		Bonus:   bonus,
		Entropy: attacker.entropy,
		Pity:    attacker.pity,
		Forced:  forced,
		Capped:  capped,
		Immune:  target.immune,
	}
	session.resolved[dedupKey] = result
	return result, nil
}

// EndSkill closes one skill session and returns the number of critical
// segments admitted to its bonus budget. Entropy and pity are per-attacker
// and are intentionally carried across skill switches and EndSkill calls.
func (r *CriticalHitEntropy) EndSkill(attackerID, skill string) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if isBlankID(attackerID) {
		return 0, ErrInvalidRequest
	}
	attacker, ok := r.attackers[attackerID]
	if !ok {
		return 0, ErrAttackerUnknown
	}
	if isBlankID(skill) {
		return 0, ErrInvalidRequest
	}
	session := attacker.skills[skill]
	if session == nil {
		return 0, nil
	}
	count := session.critSegments
	delete(attacker.skills, skill)
	r.stats.Skills++
	return count, nil
}

// EntropyOf returns the current entropy compensation of one attacker.
func (r *CriticalHitEntropy) EntropyOf(attackerID string) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	attacker, ok := r.attackers[attackerID]
	if !ok {
		return 0, ErrAttackerUnknown
	}
	return attacker.entropy, nil
}

// PityOf returns the current consecutive non-critical count of one attacker.
func (r *CriticalHitEntropy) PityOf(attackerID string) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	attacker, ok := r.attackers[attackerID]
	if !ok {
		return 0, ErrAttackerUnknown
	}
	return attacker.pity, nil
}

// RollValue returns the deterministic roll in the range zero to ninety-nine
// for one hit. The value is a pure derivation of the hit identity and is
// stable for repeated submissions; it never advances resolver state.
func (r *CriticalHitEntropy) RollValue(hit CritHit) (int, error) {
	if !validHitIdentity(hit) {
		return 0, ErrInvalidRequest
	}
	return deterministicRoll(hit), nil
}

// Stats reports the critical resolution counters.
func (r *CriticalHitEntropy) Stats() CritStats {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.stats
}

// Snapshot exports attacker entropy, pity, segment counts and resolved hits.
func (r *CriticalHitEntropy) Snapshot() ([]byte, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	file := snapshotFile{
		Format:    snapshotMagic,
		Version:   snapshotVersion,
		Config:    r.cfg,
		Stats:     r.stats,
		Steps:     r.steps,
		Targets:   make([]snapTarget, 0, len(r.targets)),
		Attackers: make([]snapAttacker, 0, len(r.attackers)),
	}
	for _, id := range sortedStringKeys(r.targets) {
		file.Targets = append(file.Targets, snapTarget{ID: id, Immune: r.targets[id].immune})
	}
	for _, id := range sortedStringKeys(r.attackers) {
		attacker := r.attackers[id]
		entry := snapAttacker{
			ID:      id,
			Entropy: attacker.entropy,
			Pity:    attacker.pity,
			Skills:  make([]snapSkill, 0, len(attacker.skills)),
		}
		for _, skillName := range sortedStringKeys(attacker.skills) {
			session := attacker.skills[skillName]
			skillEntry := snapSkill{
				Skill:        skillName,
				LastSeq:      session.lastSeq,
				CritSegments: session.critSegments,
				Resolved:     make([]snapResolved, 0, len(session.resolved)),
			}
			for key, result := range session.resolved {
				targetID, seq := splitResolvedKey(key)
				skillEntry.Resolved = append(skillEntry.Resolved, snapResolved{
					Target: targetID,
					Seq:    seq,
					Result: result,
				})
			}
			entry.Skills = append(entry.Skills, skillEntry)
		}
		file.Attackers = append(file.Attackers, entry)
	}
	return json.Marshal(file)
}

// Restore replaces the whole resolver state from a snapshot. Any malformed or
// incompatible snapshot returns ErrBadSnapshot and leaves the live state
// untouched.
func (r *CriticalHitEntropy) Restore(data []byte) error {
	if len(data) == 0 {
		return ErrBadSnapshot
	}
	var file snapshotFile
	if err := json.Unmarshal(data, &file); err != nil {
		return ErrBadSnapshot
	}
	if file.Format != snapshotMagic || file.Version != snapshotVersion {
		return ErrBadSnapshot
	}

	targets := make(map[string]*targetRecord, len(file.Targets))
	for _, entry := range file.Targets {
		if isBlankID(entry.ID) {
			return ErrBadSnapshot
		}
		if _, exists := targets[entry.ID]; exists {
			return ErrBadSnapshot
		}
		targets[entry.ID] = &targetRecord{immune: entry.Immune}
	}

	attackers := make(map[string]*attackerRecord, len(file.Attackers))
	for _, entry := range file.Attackers {
		if isBlankID(entry.ID) {
			return ErrBadSnapshot
		}
		if _, exists := attackers[entry.ID]; exists {
			return ErrBadSnapshot
		}
		record := &attackerRecord{
			entropy: entry.Entropy,
			pity:    entry.Pity,
			skills:  make(map[string]*skillSession, len(entry.Skills)),
		}
		for _, skillEntry := range entry.Skills {
			if isBlankID(skillEntry.Skill) {
				return ErrBadSnapshot
			}
			session := &skillSession{
				lastSeq:      skillEntry.LastSeq,
				critSegments: skillEntry.CritSegments,
				resolved:     make(map[string]CritResult, len(skillEntry.Resolved)),
			}
			for _, hitEntry := range skillEntry.Resolved {
				session.resolved[resolvedKey(hitEntry.Target, hitEntry.Seq)] = hitEntry.Result
			}
			record.skills[skillEntry.Skill] = session
		}
		attackers[entry.ID] = record
	}

	r.mu.Lock()
	r.targets = targets
	r.attackers = attackers
	r.stats = file.Stats
	r.steps = file.Steps
	r.mu.Unlock()
	return nil
}

// --- deterministic derivation helpers ---

func normalizeConfig(cfg CritConfig) CritConfig {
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

func isBlankID(id string) bool {
	return strings.TrimSpace(id) == ""
}

func validHitIdentity(hit CritHit) bool {
	return !isBlankID(hit.Attacker) &&
		!isBlankID(hit.Target) &&
		!isBlankID(hit.Skill) &&
		hit.HitSeq > 0
}

func resolvedKey(target string, seq int) string {
	return target + "\x00" + strconv.Itoa(seq)
}

func splitResolvedKey(key string) (string, int) {
	separator := strings.IndexByte(key, 0)
	if separator < 0 {
		return key, 0
	}
	seq, err := strconv.Atoi(key[separator+1:])
	if err != nil {
		return key[:separator], 0
	}
	return key[:separator], seq
}

func saturatingAdd(left, right int) int {
	if right <= 0 {
		return left
	}
	if left > maxInt-right {
		return maxInt
	}
	return left + right
}

// percentOfBase returns floor(base*percent/100), saturating at MaxInt for
// extreme boundary values so no overflow can produce a negative bonus.
func percentOfBase(base, percent int) int {
	if base <= 0 || percent <= 0 {
		return 0
	}
	base64 := uint64(base)
	percent64 := uint64(percent)
	if percent64 > (1<<64-1)/base64 {
		return maxInt
	}
	bonus := base64 * percent64 / 100
	if bonus > uint64(maxInt) {
		return maxInt
	}
	return int(bonus)
}

func sortedStringKeys[T any](m map[string]*T) []string {
	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

// deterministicRoll derives the stable 0..99 roll for a hit identity using
// FNV-1a followed by a splitmix finalizer. It is a pure function of the hit
// fields: the same identity always yields the same roll, independent of
// resolver history, and it allocates nothing.
func deterministicRoll(hit CritHit) int {
	const (
		fnvOffset uint64 = 1469598103934665603
		fnvPrime  uint64 = 1099511628211
	)
	hash := fnvOffset
	hash = fnvWriteString(hash, "gsb-critical-hit-entropy/v1")
	hash = fnvWriteByte(hash, 0)
	hash = fnvWriteString(hash, hit.Attacker)
	hash = fnvWriteByte(hash, 0)
	hash = fnvWriteString(hash, hit.Target)
	hash = fnvWriteByte(hash, 0)
	hash = fnvWriteString(hash, hit.Skill)
	hash = fnvWriteByte(hash, 0)
	sequence := uint64(hit.HitSeq)
	for shift := 0; shift < 8; shift++ {
		hash = fnvWriteByte(hash, byte(sequence>>(8*shift)))
	}

	mixed := hash + 0x9e3779b97f4a7c15
	mixed = (mixed ^ (mixed >> 30)) * 0xbf58476d1ce4e5b9
	mixed = (mixed ^ (mixed >> 27)) * 0x94d049bb133111eb
	mixed ^= mixed >> 31
	return int(mixed % rollModulus)
}

func fnvWriteString(hash uint64, value string) uint64 {
	for index := 0; index < len(value); index++ {
		hash ^= uint64(value[index])
		hash *= 1099511628211
	}
	return hash
}

func fnvWriteByte(hash uint64, value byte) uint64 {
	hash ^= uint64(value)
	return hash * 1099511628211
}

// --- snapshot wire types ---

type snapshotFile struct {
	Format    string         `json:"format"`
	Version   int            `json:"version"`
	Config    CritConfig     `json:"config"`
	Stats     CritStats      `json:"stats"`
	Steps     uint64         `json:"steps"`
	Targets   []snapTarget   `json:"targets"`
	Attackers []snapAttacker `json:"attackers"`
}

type snapTarget struct {
	ID     string `json:"id"`
	Immune bool   `json:"immune"`
}

type snapAttacker struct {
	ID      string      `json:"id"`
	Entropy int         `json:"entropy"`
	Pity    int         `json:"pity"`
	Skills  []snapSkill `json:"skills"`
}

type snapSkill struct {
	Skill        string         `json:"skill"`
	LastSeq      int            `json:"last_seq"`
	CritSegments int            `json:"crit_segments"`
	Resolved     []snapResolved `json:"resolved"`
}

type snapResolved struct {
	Target string     `json:"target"`
	Seq    int        `json:"seq"`
	Result CritResult `json:"result"`
}
