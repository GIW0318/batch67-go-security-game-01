package task

import (
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"sort"
	"sync"
)

// Errors reported by the pierce board.
var (
	ErrInvalidArgument  = errors.New("invalid argument")
	ErrBulletUnknown    = errors.New("bullet is not registered")
	ErrBulletExists     = errors.New("bullet is already registered")
	ErrBulletLimit      = errors.New("bullet capacity reached")
	ErrBulletInactive   = errors.New("bullet is not in flight")
	ErrBulletNotReady   = errors.New("bullet is not ready for reuse")
	ErrStaleBullet      = errors.New("bullet generation is stale")
	ErrTargetUnknown    = errors.New("target is not registered")
	ErrTargetExists     = errors.New("target is already registered")
	ErrTargetLimit      = errors.New("target capacity reached")
	ErrTargetInUse      = errors.New("target still appears in a live chain")
	ErrTargetAlreadyHit = errors.New("target is already pierced by this bullet")
	ErrPierceExhausted  = errors.New("pierce budget is exhausted")
	ErrBadSnapshot      = errors.New("malformed snapshot")
	ErrInvariant        = errors.New("board invariant violated")
)

// PierceConfig bounds one pierce board.
type PierceConfig struct {
	MaxBullets    int
	MaxTargets    int
	MaxPierce     int
	Decay         int
	CompactBudget int
}

// BulletView reports the visible state of one bullet.
type BulletView struct {
	BulletID   string
	Damage     int
	Decay      int
	Pierce     int
	Remaining  int
	Hits       int
	Generation uint64
	Active     bool
	Recalled   bool
	Revision   uint64
}

// TargetView reports the damage one target has taken from live bullet chains.
type TargetView struct {
	TargetID string
	Hits     int
	Damage   int
	Revision uint64
}

// HitView is one pierced target inside a bullet chain.
type HitView struct {
	BulletID   string
	TargetID   string
	Order      int
	Damage     int
	Generation uint64
	Revision   uint64
}

// ChainView reports the ordered chain of one bullet.
type ChainView struct {
	BulletID   string
	Generation uint64
	Targets    []string
	Damages    []int
	Remaining  int
	Exhausted  bool
	Revision   uint64
}

// HitReport is the outcome of one accepted hit.
type HitReport struct {
	BulletID   string
	TargetID   string
	Order      int
	Damage     int
	Remaining  int
	Generation uint64
	Exhausted  bool
	Revision   uint64
}

// CompactReport is the outcome of one bounded reclamation pass.
type CompactReport struct {
	Examined   int
	Dropped    int
	Remaining  int
	BudgetLeft int
	Generation uint64
}

// PierceStats counts the activity of one pierce board.
type PierceStats struct {
	Bullets    int
	Active     int
	Recalled   int
	Targets    int
	Hits       int64
	Damage     int64
	Reuses     int64
	Dropped    int64
	Rejected   int64
	Revision   uint64
	Generation uint64
}

type chainHit struct {
	targetID string
	damage   int
	revision uint64
}

type chainKey struct {
	bulletID   string
	generation uint64
	targetID   string
}

type pierceBullet struct {
	id        string
	damage    int
	decay     int
	pierce    int
	remaining int
	gen       uint64
	revision  uint64
	active    bool
	recalled  bool
	hits      []chainHit
}

type pierceTarget struct {
	id       string
	hits     int
	damage   int
	revision uint64
}

// PierceBoard arbitrates bullets, ordered pierce chains, target ledgers and
// the bounded reclamation queue.
type PierceBoard struct {
	cfg        PierceConfig
	mu         sync.Mutex
	generation uint64
	revision   uint64
	bullets    map[string]*pierceBullet
	targets    map[string]*pierceTarget
	pending    []string
	seen       map[chainKey]struct{}
	stats      PierceStats
}

// NewPierceBoard builds a usable, empty board with the given bounds.
func NewPierceBoard(cfg PierceConfig) *PierceBoard {
	return &PierceBoard{
		cfg:        cfg,
		generation: 1,
		bullets:    make(map[string]*pierceBullet),
		targets:    make(map[string]*pierceTarget),
		seen:       make(map[chainKey]struct{}),
		stats:      PierceStats{Generation: 1},
	}
}

func validPierceConfig(cfg PierceConfig) bool {
	return cfg.MaxBullets > 0 &&
		cfg.MaxTargets > 0 &&
		cfg.MaxPierce > 0 &&
		cfg.Decay > 0 &&
		cfg.CompactBudget > 0
}

func pierceDamage(base, decay, hitCount int) int {
	damage := base - decay*hitCount
	if damage < 1 {
		return 1
	}
	return damage
}

func sortedMapKeys[V any](values map[string]V) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func bulletViewLocked(bullet *pierceBullet) BulletView {
	return BulletView{
		BulletID:   bullet.id,
		Damage:     bullet.damage,
		Decay:      bullet.decay,
		Pierce:     bullet.pierce,
		Remaining:  bullet.remaining,
		Hits:       len(bullet.hits),
		Generation: bullet.gen,
		Active:     bullet.active,
		Recalled:   bullet.recalled,
		Revision:   bullet.revision,
	}
}

func targetViewLocked(target *pierceTarget) TargetView {
	return TargetView{
		TargetID: target.id,
		Hits:     target.hits,
		Damage:   target.damage,
		Revision: target.revision,
	}
}

func (b *PierceBoard) advanceRevisionLocked() uint64 {
	b.revision++
	b.stats.Revision = b.revision
	return b.revision
}

func (b *PierceBoard) advanceGenerationLocked() uint64 {
	b.generation++
	b.stats.Generation = b.generation
	return b.generation
}

func (b *PierceBoard) rejectLocked() {
	b.stats.Rejected++
}

// Config returns the bounds the board was built with.
func (b *PierceBoard) Config() PierceConfig {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.cfg
}

// Configure replaces the bounds without touching records or chains.
func (b *PierceBoard) Configure(cfg PierceConfig) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !validPierceConfig(cfg) {
		return ErrInvalidArgument
	}
	b.cfg = cfg
	b.advanceGenerationLocked()
	return nil
}

// Generation reports the current table generation of the board.
func (b *PierceBoard) Generation() uint64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.generation
}

// Revision reports the current revision of the board.
func (b *PierceBoard) Revision() uint64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.revision
}

// Stats returns the counters of the board.
func (b *PierceBoard) Stats() PierceStats {
	b.mu.Lock()
	defer b.mu.Unlock()
	stats := b.stats
	stats.Revision = b.revision
	stats.Generation = b.generation
	return stats
}

// Fire registers one bullet with its base damage and pierce budget.
func (b *PierceBoard) Fire(bulletID string, damage, pierce int) (BulletView, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	if bulletID == "" || damage <= 0 || pierce < 1 || pierce > b.cfg.MaxPierce {
		b.rejectLocked()
		return BulletView{}, ErrInvalidArgument
	}
	if _, exists := b.bullets[bulletID]; exists {
		b.rejectLocked()
		return BulletView{}, ErrBulletExists
	}
	if len(b.bullets) >= b.cfg.MaxBullets {
		b.rejectLocked()
		return BulletView{}, ErrBulletLimit
	}

	revision := b.advanceRevisionLocked()
	bullet := &pierceBullet{
		id:        bulletID,
		damage:    damage,
		decay:     b.cfg.Decay,
		pierce:    pierce,
		remaining: pierce,
		gen:       1,
		revision:  revision,
		active:    true,
	}
	b.bullets[bulletID] = bullet
	b.stats.Bullets++
	b.stats.Active++
	return bulletViewLocked(bullet), nil
}

// Recall moves one in-flight bullet to the readable reclamation queue.
func (b *PierceBoard) Recall(bulletID string) (BulletView, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	bullet := b.bullets[bulletID]
	if bullet == nil {
		b.rejectLocked()
		return BulletView{}, ErrBulletUnknown
	}
	if !bullet.active || bullet.recalled {
		b.rejectLocked()
		return BulletView{}, ErrBulletInactive
	}

	revision := b.advanceRevisionLocked()
	bullet.active = false
	bullet.recalled = true
	bullet.revision = revision
	b.pending = append(b.pending, bulletID)
	b.stats.Active--
	b.stats.Recalled++
	return bulletViewLocked(bullet), nil
}

func (b *PierceBoard) removePendingLocked(bulletID string) {
	for index, pendingID := range b.pending {
		if pendingID != bulletID {
			continue
		}
		copy(b.pending[index:], b.pending[index+1:])
		last := len(b.pending) - 1
		b.pending[last] = ""
		b.pending = b.pending[:last]
		return
	}
}

func (b *PierceBoard) rollbackChainLocked(bullet *pierceBullet, revision uint64) {
	for _, hit := range bullet.hits {
		delete(b.seen, chainKey{
			bulletID:   bullet.id,
			generation: bullet.gen,
			targetID:   hit.targetID,
		})
		if target := b.targets[hit.targetID]; target != nil {
			target.hits--
			target.damage -= hit.damage
			target.revision = revision
		}
	}
}

// Reuse revives a recalled bullet with a new generation and empty chain.
func (b *PierceBoard) Reuse(bulletID string) (BulletView, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	bullet := b.bullets[bulletID]
	if bullet == nil {
		b.rejectLocked()
		return BulletView{}, ErrBulletUnknown
	}
	if bullet.active || !bullet.recalled {
		b.rejectLocked()
		return BulletView{}, ErrBulletNotReady
	}

	revision := b.advanceRevisionLocked()
	b.rollbackChainLocked(bullet, revision)
	b.removePendingLocked(bulletID)

	bullet.hits = nil
	bullet.gen++
	bullet.remaining = bullet.pierce
	bullet.active = true
	bullet.recalled = false
	bullet.revision = revision

	b.stats.Active++
	b.stats.Recalled--
	b.stats.Reuses++
	return bulletViewLocked(bullet), nil
}

// Bullet reports one registered bullet.
func (b *PierceBoard) Bullet(bulletID string) (BulletView, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	bullet := b.bullets[bulletID]
	if bullet == nil {
		return BulletView{}, false
	}
	return bulletViewLocked(bullet), true
}

// Bullets reports every registered bullet in ascending identifier order.
func (b *PierceBoard) Bullets() []BulletView {
	b.mu.Lock()
	defer b.mu.Unlock()
	ids := sortedMapKeys(b.bullets)
	views := make([]BulletView, 0, len(ids))
	for _, id := range ids {
		views = append(views, bulletViewLocked(b.bullets[id]))
	}
	return views
}

// Active reports every bullet still in flight in ascending identifier order.
func (b *PierceBoard) Active() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	ids := make([]string, 0, len(b.bullets))
	for id, bullet := range b.bullets {
		if bullet.active {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	return ids
}

// Recalled reports every recalled bullet in ascending identifier order.
func (b *PierceBoard) Recalled() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	ids := make([]string, 0, len(b.bullets))
	for id, bullet := range b.bullets {
		if bullet.recalled {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	return ids
}

// Hit accepts one ordered pierce settlement.
func (b *PierceBoard) Hit(bulletID, targetID string, expectedGen uint64) (HitReport, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	if bulletID == "" || targetID == "" {
		b.rejectLocked()
		return HitReport{}, ErrInvalidArgument
	}
	bullet := b.bullets[bulletID]
	if bullet == nil {
		b.rejectLocked()
		return HitReport{}, ErrBulletUnknown
	}
	if !bullet.active || bullet.recalled {
		b.rejectLocked()
		return HitReport{}, ErrBulletInactive
	}
	if expectedGen != bullet.gen {
		b.rejectLocked()
		return HitReport{}, ErrStaleBullet
	}
	target := b.targets[targetID]
	if target == nil {
		b.rejectLocked()
		return HitReport{}, ErrTargetUnknown
	}

	key := chainKey{
		bulletID:   bullet.id,
		generation: bullet.gen,
		targetID:   target.id,
	}
	if _, duplicated := b.seen[key]; duplicated {
		b.rejectLocked()
		return HitReport{}, ErrTargetAlreadyHit
	}
	if bullet.remaining <= 0 {
		b.rejectLocked()
		return HitReport{}, ErrPierceExhausted
	}

	damage := pierceDamage(bullet.damage, bullet.decay, len(bullet.hits))
	revision := b.advanceRevisionLocked()
	hit := chainHit{
		targetID: target.id,
		damage:   damage,
		revision: revision,
	}
	order := len(bullet.hits)
	bullet.hits = append(bullet.hits, hit)
	b.seen[key] = struct{}{}
	bullet.remaining--
	bullet.revision = revision

	target.hits++
	target.damage += damage
	target.revision = revision

	b.stats.Hits++
	b.stats.Damage += int64(damage)

	return HitReport{
		BulletID:   bullet.id,
		TargetID:   target.id,
		Order:      order,
		Damage:     damage,
		Remaining:  bullet.remaining,
		Generation: bullet.gen,
		Exhausted:  bullet.remaining == 0,
		Revision:   revision,
	}, nil
}

// Chain reports the ordered chain of one bullet.
func (b *PierceBoard) Chain(bulletID string) (ChainView, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	bullet := b.bullets[bulletID]
	if bullet == nil {
		return ChainView{}, false
	}
	targets := make([]string, len(bullet.hits))
	damages := make([]int, len(bullet.hits))
	for index, hit := range bullet.hits {
		targets[index] = hit.targetID
		damages[index] = hit.damage
	}
	return ChainView{
		BulletID:   bullet.id,
		Generation: bullet.gen,
		Targets:    targets,
		Damages:    damages,
		Remaining:  bullet.remaining,
		Exhausted:  bullet.remaining == 0,
		Revision:   bullet.revision,
	}, true
}

// Hits reports every pierced target of one bullet in chain order.
func (b *PierceBoard) Hits(bulletID string) []HitView {
	b.mu.Lock()
	defer b.mu.Unlock()
	bullet := b.bullets[bulletID]
	if bullet == nil {
		return nil
	}
	hits := make([]HitView, 0, len(bullet.hits))
	for index, hit := range bullet.hits {
		hits = append(hits, HitView{
			BulletID:   bullet.id,
			TargetID:   hit.targetID,
			Order:      index,
			Damage:     hit.damage,
			Generation: bullet.gen,
			Revision:   hit.revision,
		})
	}
	return hits
}

// PierceLeft reports the remaining pierce budget of one bullet.
func (b *PierceBoard) PierceLeft(bulletID string) (int, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	bullet := b.bullets[bulletID]
	if bullet == nil {
		return 0, false
	}
	return bullet.remaining, true
}

// NextDamage reports the damage the next hit of one bullet would deal.
func (b *PierceBoard) NextDamage(bulletID string) (int, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	bullet := b.bullets[bulletID]
	if bullet == nil {
		return 0, false
	}
	return pierceDamage(bullet.damage, bullet.decay, len(bullet.hits)), true
}

// RegisterTarget registers one target.
func (b *PierceBoard) RegisterTarget(targetID string) (TargetView, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	if targetID == "" {
		b.rejectLocked()
		return TargetView{}, ErrInvalidArgument
	}
	if _, exists := b.targets[targetID]; exists {
		b.rejectLocked()
		return TargetView{}, ErrTargetExists
	}
	if len(b.targets) >= b.cfg.MaxTargets {
		b.rejectLocked()
		return TargetView{}, ErrTargetLimit
	}

	revision := b.advanceRevisionLocked()
	target := &pierceTarget{id: targetID, revision: revision}
	b.targets[targetID] = target
	b.stats.Targets++
	return targetViewLocked(target), nil
}

// UnregisterTarget removes one target with no current chain reference.
func (b *PierceBoard) UnregisterTarget(targetID string) error {
	b.mu.Lock()
	defer b.mu.Unlock()

	target := b.targets[targetID]
	if target == nil {
		b.rejectLocked()
		return ErrTargetUnknown
	}
	if target.hits != 0 {
		b.rejectLocked()
		return ErrTargetInUse
	}

	delete(b.targets, targetID)
	b.advanceRevisionLocked()
	b.stats.Targets--
	return nil
}

// Target reports one registered target and its current ledger row.
func (b *PierceBoard) Target(targetID string) (TargetView, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	target := b.targets[targetID]
	if target == nil {
		return TargetView{}, false
	}
	return targetViewLocked(target), true
}

// Targets reports every registered target in ascending identifier order.
func (b *PierceBoard) Targets() []TargetView {
	b.mu.Lock()
	defer b.mu.Unlock()
	ids := sortedMapKeys(b.targets)
	views := make([]TargetView, 0, len(ids))
	for _, id := range ids {
		views = append(views, targetViewLocked(b.targets[id]))
	}
	return views
}

// Compact reclaims at most CompactBudget recalled bullets, oldest first.
func (b *PierceBoard) Compact() (CompactReport, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	budget := b.cfg.CompactBudget
	if budget < 0 {
		budget = 0
	}
	queueLength := len(b.pending)
	examined := budget
	if examined > queueLength {
		examined = queueLength
	}
	report := CompactReport{
		Examined:   examined,
		Remaining:  queueLength - examined,
		BudgetLeft: budget - examined,
		Generation: b.generation,
	}
	if examined == 0 {
		return report, nil
	}

	for index := 0; index < examined; index++ {
		if b.bullets[b.pending[index]] == nil {
			return CompactReport{}, fmt.Errorf("%w: pending bullet is missing", ErrInvariant)
		}
	}

	dropped := 0
	for index := 0; index < examined; index++ {
		bulletID := b.pending[index]
		bullet := b.bullets[bulletID]
		b.rollbackChainLocked(bullet, b.revision)
		delete(b.bullets, bulletID)
		b.stats.Bullets--
		b.stats.Recalled--
		b.stats.Dropped++
		dropped++
	}
	for index := 0; index < examined; index++ {
		b.pending[index] = ""
	}
	b.pending = b.pending[examined:]

	if dropped > 0 {
		report.Generation = b.advanceGenerationLocked()
	}
	report.Dropped = dropped
	report.Remaining = len(b.pending)
	return report, nil
}

func invariantError(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrInvariant, fmt.Sprintf(format, args...))
}

// Validate checks that chains, ledgers, queues, indexes and counters agree.
func (b *PierceBoard) Validate() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.validateLocked()
}

func (b *PierceBoard) validateLocked() error {
	if !validPierceConfig(b.cfg) {
		return invariantError("configuration is not positive")
	}
	if b.generation < 1 || b.revision < 0 {
		return invariantError("invalid generation or revision")
	}
	if b.stats.Generation != b.generation || b.stats.Revision != b.revision {
		return invariantError("stats revision or generation is stale")
	}
	if b.stats.Bullets != len(b.bullets) || b.stats.Targets != len(b.targets) {
		return invariantError("population gauge mismatch")
	}
	if b.stats.Hits < 0 || b.stats.Damage < 0 || b.stats.Reuses < 0 ||
		b.stats.Dropped < 0 || b.stats.Rejected < 0 {
		return invariantError("negative activity counter")
	}

	activeCount := 0
	recalledCount := 0
	expectedTargetHits := make(map[string]int, len(b.targets))
	expectedTargetDamage := make(map[string]int, len(b.targets))
	expectedSeen := make(map[chainKey]struct{})
	totalHits := 0

	for bulletID, bullet := range b.bullets {
		if bullet == nil || bullet.id != bulletID || bullet.id == "" {
			return invariantError("bullet map key does not match record")
		}
		if bullet.gen < 1 || bullet.revision == 0 || bullet.revision > b.revision {
			return invariantError("bullet generation or revision is invalid")
		}
		if bullet.damage <= 0 || bullet.decay <= 0 || bullet.pierce <= 0 {
			return invariantError("bullet bounds are invalid")
		}
		if bullet.remaining < 0 || bullet.remaining > bullet.pierce ||
			bullet.remaining != bullet.pierce-len(bullet.hits) || len(bullet.hits) > bullet.pierce {
			return invariantError("bullet pierce accounting is invalid")
		}
		if bullet.active == bullet.recalled {
			return invariantError("bullet must be exactly active or recalled")
		}
		if bullet.active {
			activeCount++
		} else {
			recalledCount++
		}

		chainTargets := make(map[string]struct{}, len(bullet.hits))
		for index, hit := range bullet.hits {
			if hit.targetID == "" || hit.revision == 0 || hit.revision > b.revision {
				return invariantError("chain hit metadata is invalid")
			}
			target := b.targets[hit.targetID]
			if target == nil || target.id != hit.targetID {
				return invariantError("chain references unknown target %q", hit.targetID)
			}
			expectedDamage := pierceDamage(bullet.damage, bullet.decay, index)
			if hit.damage != expectedDamage || hit.damage < 1 {
				return invariantError("chain damage for %s/%s is wrong", bulletID, hit.targetID)
			}
			if _, duplicated := chainTargets[hit.targetID]; duplicated {
				return invariantError("chain contains duplicate target %q", hit.targetID)
			}
			chainTargets[hit.targetID] = struct{}{}

			key := chainKey{bulletID: bullet.id, generation: bullet.gen, targetID: hit.targetID}
			if _, duplicated := expectedSeen[key]; duplicated {
				return invariantError("global chain index has duplicate key")
			}
			expectedSeen[key] = struct{}{}
			expectedTargetHits[hit.targetID]++
			expectedTargetDamage[hit.targetID] += hit.damage
			totalHits++
		}
	}

	if b.stats.Active != activeCount || b.stats.Recalled != recalledCount {
		return invariantError("status gauge mismatch")
	}
	if b.stats.Recalled != len(b.pending) {
		return invariantError("recall queue length mismatch")
	}

	pendingIDs := make(map[string]struct{}, len(b.pending))
	for _, bulletID := range b.pending {
		bullet := b.bullets[bulletID]
		if bullet == nil {
			return invariantError("pending bullet %q is missing", bulletID)
		}
		if !bullet.recalled || bullet.active {
			return invariantError("pending bullet %q is not recalled", bulletID)
		}
		if _, duplicated := pendingIDs[bulletID]; duplicated {
			return invariantError("pending queue contains duplicate %q", bulletID)
		}
		pendingIDs[bulletID] = struct{}{}
	}
	for bulletID, bullet := range b.bullets {
		if bullet.recalled {
			if _, queued := pendingIDs[bulletID]; !queued {
				return invariantError("recalled bullet %q is absent from queue", bulletID)
			}
		}
	}

	if len(b.seen) != len(expectedSeen) {
		return invariantError("chain dedupe index size mismatch")
	}
	for key := range expectedSeen {
		if _, exists := b.seen[key]; !exists {
			return invariantError("chain dedupe index missing %+v", key)
		}
	}

	for targetID, target := range b.targets {
		if target == nil || target.id != targetID || target.revision == 0 || target.revision > b.revision {
			return invariantError("target metadata is invalid")
		}
		if target.hits != expectedTargetHits[targetID] {
			return invariantError("target %q hit ledger differs from chains", targetID)
		}
		if target.damage != expectedTargetDamage[targetID] {
			return invariantError("target %q damage ledger differs from chains", targetID)
		}
		if target.hits < 0 || target.damage < 0 {
			return invariantError("target ledger is negative")
		}
	}
	return nil
}

const (
	pierceSnapshotMagic             = "PCHAIN01"
	pierceSnapshotVersion    uint16 = 1
	pierceSnapshotHeaderSize        = 18
)

type snapshotTargetRecord struct {
	id       string
	hits     int
	damage   int
	revision uint64
}

type snapshotHitRecord struct {
	targetID string
	damage   int
	revision uint64
}

type snapshotBulletRecord struct {
	id        string
	damage    int
	decay     int
	pierce    int
	remaining int
	gen       uint64
	revision  uint64
	active    bool
	recalled  bool
	hits      []snapshotHitRecord
}

type snapshotState struct {
	cfg        PierceConfig
	generation uint64
	revision   uint64
	stats      PierceStats
	targets    []snapshotTargetRecord
	bullets    []snapshotBulletRecord
	pending    []string
}

type snapshotWriter struct {
	buf []byte
}

func (writer *snapshotWriter) writeByte(value byte) {
	writer.buf = append(writer.buf, value)
}

func (writer *snapshotWriter) writeUint16(value uint16) {
	var encoded [2]byte
	binary.LittleEndian.PutUint16(encoded[:], value)
	writer.buf = append(writer.buf, encoded[:]...)
}

func (writer *snapshotWriter) writeUint32(value uint32) {
	var encoded [4]byte
	binary.LittleEndian.PutUint32(encoded[:], value)
	writer.buf = append(writer.buf, encoded[:]...)
}

func (writer *snapshotWriter) writeUint64(value uint64) {
	var encoded [8]byte
	binary.LittleEndian.PutUint64(encoded[:], value)
	writer.buf = append(writer.buf, encoded[:]...)
}

func (writer *snapshotWriter) writeInt(value int) {
	writer.writeUint64(uint64(value))
}

func (writer *snapshotWriter) writeInt64(value int64) {
	writer.writeUint64(uint64(value))
}

func (writer *snapshotWriter) writeString(value string) {
	writer.writeUint32(uint32(len(value)))
	writer.buf = append(writer.buf, value...)
}

func (writer *snapshotWriter) writeBool(value bool) {
	if value {
		writer.writeByte(1)
	} else {
		writer.writeByte(0)
	}
}

type snapshotReader struct {
	data []byte
	pos  int
}

func (reader *snapshotReader) readBytes(count int) ([]byte, error) {
	if count < 0 || reader.pos+count > len(reader.data) {
		return nil, ErrBadSnapshot
	}
	value := reader.data[reader.pos : reader.pos+count]
	reader.pos += count
	return value, nil
}

func (reader *snapshotReader) readByte() (byte, error) {
	value, err := reader.readBytes(1)
	if err != nil {
		return 0, err
	}
	return value[0], nil
}

func (reader *snapshotReader) readUint16() (uint16, error) {
	value, err := reader.readBytes(2)
	if err != nil {
		return 0, err
	}
	return binary.LittleEndian.Uint16(value), nil
}

func (reader *snapshotReader) readUint32() (uint32, error) {
	value, err := reader.readBytes(4)
	if err != nil {
		return 0, err
	}
	return binary.LittleEndian.Uint32(value), nil
}

func (reader *snapshotReader) readUint64() (uint64, error) {
	value, err := reader.readBytes(8)
	if err != nil {
		return 0, err
	}
	return binary.LittleEndian.Uint64(value), nil
}

func (reader *snapshotReader) readInt() (int, error) {
	value, err := reader.readUint64()
	if err != nil {
		return 0, err
	}
	const maxInt = int64(^uint(0) >> 1)
	if value > uint64(maxInt) {
		return 0, ErrBadSnapshot
	}
	return int(value), nil
}

func (reader *snapshotReader) readInt64() (int64, error) {
	value, err := reader.readUint64()
	if err != nil {
		return 0, err
	}
	return int64(value), nil
}

func (reader *snapshotReader) readString() (string, error) {
	length, err := reader.readUint32()
	if err != nil {
		return "", err
	}
	value, err := reader.readBytes(int(length))
	if err != nil {
		return "", err
	}
	return string(value), nil
}

func (reader *snapshotReader) readBool() (bool, error) {
	value, err := reader.readByte()
	if err != nil {
		return false, err
	}
	if value > 1 {
		return false, ErrBadSnapshot
	}
	return value == 1, nil
}

func encodePierceSnapshot(state *snapshotState) ([]byte, error) {
	var writer snapshotWriter
	writer.writeInt(state.cfg.MaxBullets)
	writer.writeInt(state.cfg.MaxTargets)
	writer.writeInt(state.cfg.MaxPierce)
	writer.writeInt(state.cfg.Decay)
	writer.writeInt(state.cfg.CompactBudget)
	writer.writeUint64(state.generation)
	writer.writeUint64(state.revision)

	writer.writeInt(state.stats.Bullets)
	writer.writeInt(state.stats.Active)
	writer.writeInt(state.stats.Recalled)
	writer.writeInt(state.stats.Targets)
	writer.writeInt64(state.stats.Hits)
	writer.writeInt64(state.stats.Damage)
	writer.writeInt64(state.stats.Reuses)
	writer.writeInt64(state.stats.Dropped)
	writer.writeInt64(state.stats.Rejected)
	writer.writeUint64(state.stats.Revision)
	writer.writeUint64(state.stats.Generation)

	writer.writeUint32(uint32(len(state.targets)))
	for _, target := range state.targets {
		writer.writeString(target.id)
		writer.writeInt(target.hits)
		writer.writeInt(target.damage)
		writer.writeUint64(target.revision)
	}

	writer.writeUint32(uint32(len(state.bullets)))
	for _, bullet := range state.bullets {
		writer.writeString(bullet.id)
		writer.writeInt(bullet.damage)
		writer.writeInt(bullet.decay)
		writer.writeInt(bullet.pierce)
		writer.writeInt(bullet.remaining)
		writer.writeUint64(bullet.gen)
		writer.writeUint64(bullet.revision)
		writer.writeBool(bullet.active)
		writer.writeBool(bullet.recalled)
		writer.writeUint32(uint32(len(bullet.hits)))
		for _, hit := range bullet.hits {
			writer.writeString(hit.targetID)
			writer.writeInt(hit.damage)
			writer.writeUint64(hit.revision)
		}
	}

	writer.writeUint32(uint32(len(state.pending)))
	for _, bulletID := range state.pending {
		writer.writeString(bulletID)
	}

	body := writer.buf
	if uint64(len(body)) > uint64(^uint32(0)) {
		return nil, ErrBadSnapshot
	}
	frame := make([]byte, pierceSnapshotHeaderSize+len(body))
	copy(frame[:8], pierceSnapshotMagic)
	binary.LittleEndian.PutUint16(frame[8:10], pierceSnapshotVersion)
	binary.LittleEndian.PutUint32(frame[10:14], uint32(len(body)))
	binary.LittleEndian.PutUint32(frame[14:18], crc32.ChecksumIEEE(body))
	copy(frame[pierceSnapshotHeaderSize:], body)
	return frame, nil
}

func decodePierceSnapshot(data []byte) (*snapshotState, error) {
	if len(data) < pierceSnapshotHeaderSize {
		return nil, ErrBadSnapshot
	}
	if string(data[:8]) != pierceSnapshotMagic {
		return nil, ErrBadSnapshot
	}
	if binary.LittleEndian.Uint16(data[8:10]) != pierceSnapshotVersion {
		return nil, ErrBadSnapshot
	}
	bodyLength := int(binary.LittleEndian.Uint32(data[10:14]))
	checksum := binary.LittleEndian.Uint32(data[14:18])
	if bodyLength < 0 || pierceSnapshotHeaderSize+bodyLength != len(data) {
		return nil, ErrBadSnapshot
	}
	body := data[pierceSnapshotHeaderSize:]
	if crc32.ChecksumIEEE(body) != checksum {
		return nil, ErrBadSnapshot
	}

	reader := &snapshotReader{data: body}
	state := &snapshotState{}
	var err error
	if state.cfg.MaxBullets, err = reader.readInt(); err != nil {
		return nil, err
	}
	if state.cfg.MaxTargets, err = reader.readInt(); err != nil {
		return nil, err
	}
	if state.cfg.MaxPierce, err = reader.readInt(); err != nil {
		return nil, err
	}
	if state.cfg.Decay, err = reader.readInt(); err != nil {
		return nil, err
	}
	if state.cfg.CompactBudget, err = reader.readInt(); err != nil {
		return nil, err
	}
	if state.generation, err = reader.readUint64(); err != nil {
		return nil, err
	}
	if state.revision, err = reader.readUint64(); err != nil {
		return nil, err
	}
	if state.stats.Bullets, err = reader.readInt(); err != nil {
		return nil, err
	}
	if state.stats.Active, err = reader.readInt(); err != nil {
		return nil, err
	}
	if state.stats.Recalled, err = reader.readInt(); err != nil {
		return nil, err
	}
	if state.stats.Targets, err = reader.readInt(); err != nil {
		return nil, err
	}
	if state.stats.Hits, err = reader.readInt64(); err != nil {
		return nil, err
	}
	if state.stats.Damage, err = reader.readInt64(); err != nil {
		return nil, err
	}
	if state.stats.Reuses, err = reader.readInt64(); err != nil {
		return nil, err
	}
	if state.stats.Dropped, err = reader.readInt64(); err != nil {
		return nil, err
	}
	if state.stats.Rejected, err = reader.readInt64(); err != nil {
		return nil, err
	}
	if state.stats.Revision, err = reader.readUint64(); err != nil {
		return nil, err
	}
	if state.stats.Generation, err = reader.readUint64(); err != nil {
		return nil, err
	}

	targetCount, err := reader.readUint32()
	if err != nil {
		return nil, err
	}
	for index := uint32(0); index < targetCount; index++ {
		record := snapshotTargetRecord{}
		if record.id, err = reader.readString(); err != nil {
			return nil, err
		}
		if record.hits, err = reader.readInt(); err != nil {
			return nil, err
		}
		if record.damage, err = reader.readInt(); err != nil {
			return nil, err
		}
		if record.revision, err = reader.readUint64(); err != nil {
			return nil, err
		}
		state.targets = append(state.targets, record)
	}

	bulletCount, err := reader.readUint32()
	if err != nil {
		return nil, err
	}
	for index := uint32(0); index < bulletCount; index++ {
		record := snapshotBulletRecord{}
		if record.id, err = reader.readString(); err != nil {
			return nil, err
		}
		if record.damage, err = reader.readInt(); err != nil {
			return nil, err
		}
		if record.decay, err = reader.readInt(); err != nil {
			return nil, err
		}
		if record.pierce, err = reader.readInt(); err != nil {
			return nil, err
		}
		if record.remaining, err = reader.readInt(); err != nil {
			return nil, err
		}
		if record.gen, err = reader.readUint64(); err != nil {
			return nil, err
		}
		if record.revision, err = reader.readUint64(); err != nil {
			return nil, err
		}
		if record.active, err = reader.readBool(); err != nil {
			return nil, err
		}
		if record.recalled, err = reader.readBool(); err != nil {
			return nil, err
		}
		hitCount, err := reader.readUint32()
		if err != nil {
			return nil, err
		}
		for hitIndex := uint32(0); hitIndex < hitCount; hitIndex++ {
			hit := snapshotHitRecord{}
			if hit.targetID, err = reader.readString(); err != nil {
				return nil, err
			}
			if hit.damage, err = reader.readInt(); err != nil {
				return nil, err
			}
			if hit.revision, err = reader.readUint64(); err != nil {
				return nil, err
			}
			record.hits = append(record.hits, hit)
		}
		state.bullets = append(state.bullets, record)
	}

	pendingCount, err := reader.readUint32()
	if err != nil {
		return nil, err
	}
	for index := uint32(0); index < pendingCount; index++ {
		bulletID, err := reader.readString()
		if err != nil {
			return nil, err
		}
		state.pending = append(state.pending, bulletID)
	}
	if reader.pos != len(body) {
		return nil, ErrBadSnapshot
	}
	return state, nil
}

func buildPierceBoard(state *snapshotState) (*PierceBoard, error) {
	if !validPierceConfig(state.cfg) {
		return nil, ErrBadSnapshot
	}
	board := NewPierceBoard(state.cfg)
	board.generation = state.generation
	board.revision = state.revision
	board.stats = state.stats
	board.stats.Revision = state.revision
	board.stats.Generation = state.generation

	board.targets = make(map[string]*pierceTarget, len(state.targets))
	for _, record := range state.targets {
		if record.id == "" {
			return nil, ErrBadSnapshot
		}
		if _, exists := board.targets[record.id]; exists {
			return nil, ErrBadSnapshot
		}
		board.targets[record.id] = &pierceTarget{
			id:       record.id,
			hits:     record.hits,
			damage:   record.damage,
			revision: record.revision,
		}
	}

	board.bullets = make(map[string]*pierceBullet, len(state.bullets))
	board.seen = make(map[chainKey]struct{})
	for _, record := range state.bullets {
		if record.id == "" {
			return nil, ErrBadSnapshot
		}
		if _, exists := board.bullets[record.id]; exists {
			return nil, ErrBadSnapshot
		}
		bullet := &pierceBullet{
			id:        record.id,
			damage:    record.damage,
			decay:     record.decay,
			pierce:    record.pierce,
			remaining: record.remaining,
			gen:       record.gen,
			revision:  record.revision,
			active:    record.active,
			recalled:  record.recalled,
			hits:      make([]chainHit, 0, len(record.hits)),
		}
		for _, recordHit := range record.hits {
			bullet.hits = append(bullet.hits, chainHit{
				targetID: recordHit.targetID,
				damage:   recordHit.damage,
				revision: recordHit.revision,
			})
			board.seen[chainKey{
				bulletID:   bullet.id,
				generation: bullet.gen,
				targetID:   recordHit.targetID,
			}] = struct{}{}
		}
		board.bullets[record.id] = bullet
	}

	board.pending = append([]string(nil), state.pending...)
	board.stats.Bullets = len(board.bullets)
	board.stats.Targets = len(board.targets)
	activeCount := 0
	recalledCount := 0
	for _, bullet := range board.bullets {
		if bullet.active {
			activeCount++
		}
		if bullet.recalled {
			recalledCount++
		}
	}
	board.stats.Active = activeCount
	board.stats.Recalled = recalledCount

	if err := board.validateLocked(); err != nil {
		return nil, err
	}
	return board, nil
}

// Snapshot exports the complete board as an opaque checksummed payload.
func (b *PierceBoard) Snapshot() ([]byte, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	b.advanceGenerationLocked()
	state := &snapshotState{
		cfg:        b.cfg,
		generation: b.generation,
		revision:   b.revision,
		stats:      b.stats,
	}

	targetIDs := sortedMapKeys(b.targets)
	state.targets = make([]snapshotTargetRecord, 0, len(targetIDs))
	for _, targetID := range targetIDs {
		target := b.targets[targetID]
		state.targets = append(state.targets, snapshotTargetRecord{
			id:       target.id,
			hits:     target.hits,
			damage:   target.damage,
			revision: target.revision,
		})
	}

	bulletIDs := sortedMapKeys(b.bullets)
	state.bullets = make([]snapshotBulletRecord, 0, len(bulletIDs))
	for _, bulletID := range bulletIDs {
		bullet := b.bullets[bulletID]
		record := snapshotBulletRecord{
			id:        bullet.id,
			damage:    bullet.damage,
			decay:     bullet.decay,
			pierce:    bullet.pierce,
			remaining: bullet.remaining,
			gen:       bullet.gen,
			revision:  bullet.revision,
			active:    bullet.active,
			recalled:  bullet.recalled,
			hits:      make([]snapshotHitRecord, 0, len(bullet.hits)),
		}
		for _, hit := range bullet.hits {
			record.hits = append(record.hits, snapshotHitRecord{
				targetID: hit.targetID,
				damage:   hit.damage,
				revision: hit.revision,
			})
		}
		state.bullets = append(state.bullets, record)
	}

	state.pending = append([]string(nil), b.pending...)
	return encodePierceSnapshot(state)
}

// Restore replaces the whole board after complete decode and validation.
func (b *PierceBoard) Restore(data []byte) error {
	state, err := decodePierceSnapshot(data)
	if err != nil {
		return err
	}
	candidate, err := buildPierceBoard(state)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrBadSnapshot, err)
	}

	b.mu.Lock()
	defer b.mu.Unlock()
	b.cfg = candidate.cfg
	b.generation = candidate.generation
	b.revision = candidate.revision
	b.bullets = candidate.bullets
	b.targets = candidate.targets
	b.pending = candidate.pending
	b.seen = candidate.seen
	b.stats = candidate.stats
	return nil
}
