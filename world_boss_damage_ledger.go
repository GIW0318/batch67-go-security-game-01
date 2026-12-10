package task

import (
	"encoding/json"
	"errors"
	"sync"
)

// Errors reported while registering bosses, counting damage and paying
// settlement awards.
var (
	ErrInvalidArgument    = errors.New("invalid argument")
	ErrBossExists         = errors.New("boss already registered")
	ErrBossMissing        = errors.New("boss not found")
	ErrBossLimit          = errors.New("boss limit reached")
	ErrBossClosed         = errors.New("boss is already defeated")
	ErrBossNotDefeated    = errors.New("boss is not defeated yet")
	ErrParticipantMissing = errors.New("participant not found")
	ErrParticipantLimit   = errors.New("participant limit reached")
	ErrDamageCap          = errors.New("damage cap reached")
	ErrAlreadySettled     = errors.New("participant already settled")
	ErrBadSnapshot        = errors.New("malformed snapshot")
)

// Boss states kept by the ledger.
const (
	BossOpen     = "open"
	BossDefeated = "defeated"

	worldBossSnapshotVersion = 1
	maxSettleInspectRecords  = 32
)

// BossConfig bounds one world boss season.
type BossConfig struct {
	MaxBosses       int // registered bosses
	MaxParticipants int // participants one boss may hold
	MaxHitDamage    int // damage accepted by one hit
	DamageCap       int // damage one player may deal to one boss
	SettleBudget    int // participant records inspected by one settlement pass
}

// BossRequest asks to register one world boss.
type BossRequest struct {
	BossID      string
	MaxHP       int
	RewardUnits int // reward units one settled participant receives
}

// Boss is the visible record of one world boss.
type Boss struct {
	BossID       string
	MaxHP        int
	HP           int
	State        string
	Participants int
	TotalDamage  int
	RewardUnits  int
	Sequence     uint64
	Generation   uint64
}

// DamageRecord is the visible damage one player dealt to one boss.
type DamageRecord struct {
	BossID     string
	PlayerID   string
	Damage     int
	Hits       int
	Sequence   uint64
	Generation uint64
}

// Standing is one position in the damage ranking of one boss.
type Standing struct {
	BossID     string
	PlayerID   string
	Position   int
	Damage     int
	Generation uint64
}

// Award is the visible settlement of one participant.
type Award struct {
	BossID      string
	PlayerID    string
	RewardUnits int
	Position    int
	Sequence    uint64
	Generation  uint64
}

// SettleReport is the outcome of one bounded settlement pass.
type SettleReport struct {
	Examined   int // participant records inspected in this pass
	Settled    int // participants paid in this pass
	Retained   int // inspected participants that were already settled
	BudgetLeft int // records the pass was allowed to inspect but did not
	Generation uint64
}

// BossStats counts the activity of one world boss season.
type BossStats struct {
	Bosses       int // registered bosses
	Participants int // participants across every boss
	Damage       int // damage dealt across every boss
	Awards       int // settlement awards paid
	RewardUnits  int // reward units paid
	Registered   int64
	Hits         int64
	SettledTotal int64
	Rejected     int64
	Generation   uint64
}

// rankKey orders standings by descending damage and ascending join order.
type rankKey struct {
	damage    int
	joinOrder uint64
}

func rankKeyLess(left, right rankKey) bool {
	if left.damage != right.damage {
		return left.damage > right.damage
	}
	return left.joinOrder < right.joinOrder
}

// rankNode is an order-statistic treap node embedded in a participant record.
type rankNode struct {
	key      rankKey
	left     *rankNode
	right    *rankNode
	parent   *rankNode
	priority uint64
	size     int
	owner    *participantState
}

func rankNodeSize(node *rankNode) int {
	if node == nil {
		return 0
	}
	return node.size
}

func rankNodeRefresh(node *rankNode) {
	node.size = 1 + rankNodeSize(node.left) + rankNodeSize(node.right)
}

func rankRotateRight(root *rankNode) *rankNode {
	child := root.left
	rootParent := root.parent
	root.left = child.right
	if root.left != nil {
		root.left.parent = root
	}
	child.right = root
	root.parent = child
	child.parent = rootParent
	rankNodeRefresh(root)
	rankNodeRefresh(child)
	return child
}

func rankRotateLeft(root *rankNode) *rankNode {
	child := root.right
	rootParent := root.parent
	root.right = child.left
	if root.right != nil {
		root.right.parent = root
	}
	child.left = root
	root.parent = child
	child.parent = rootParent
	rankNodeRefresh(root)
	rankNodeRefresh(child)
	return child
}

func rankInsert(root, node *rankNode) *rankNode {
	if root == nil {
		node.size = 1
		node.parent = nil
		return node
	}
	if rankKeyLess(node.key, root.key) {
		inserted := rankInsert(root.left, node)
		root.left = inserted
		inserted.parent = root
		if root.left.priority > root.priority {
			root = rankRotateRight(root)
		}
	} else {
		inserted := rankInsert(root.right, node)
		root.right = inserted
		inserted.parent = root
		if root.right.priority > root.priority {
			root = rankRotateLeft(root)
		}
	}
	rankNodeRefresh(root)
	return root
}

func rankRemove(root *rankNode, key rankKey) *rankNode {
	if root == nil {
		return nil
	}
	if key == root.key {
		if root.left == nil {
			replacement := root.right
			if replacement != nil {
				replacement.parent = root.parent
			}
			root.parent = nil
			return replacement
		}
		if root.right == nil {
			replacement := root.left
			if replacement != nil {
				replacement.parent = root.parent
			}
			root.parent = nil
			return replacement
		}
		if root.left.priority > root.right.priority {
			root = rankRotateRight(root)
			root.right = rankRemove(root.right, key)
			if root.right != nil {
				root.right.parent = root
			}
		} else {
			root = rankRotateLeft(root)
			root.left = rankRemove(root.left, key)
			if root.left != nil {
				root.left.parent = root
			}
		}
	} else if rankKeyLess(key, root.key) {
		root.left = rankRemove(root.left, key)
		if root.left != nil {
			root.left.parent = root
		}
	} else {
		root.right = rankRemove(root.right, key)
		if root.right != nil {
			root.right.parent = root
		}
	}
	rankNodeRefresh(root)
	return root
}

// rankPositionOf returns the one-based rank of a node already linked into the
// tree. It walks parent pointers and aggregates subtree sizes, so a point
// rank query performs no ordering-key comparisons.
func rankPositionOf(node *rankNode) int {
	if node == nil {
		return 0
	}
	position := rankNodeSize(node.left) + 1
	for current := node; current.parent != nil; current = current.parent {
		parent := current.parent
		if current == parent.right {
			position += rankNodeSize(parent.left) + 1
		}
	}
	return position
}

func rankKth(root *rankNode, zeroBasedPosition int) *rankNode {
	for root != nil {
		leftSize := rankNodeSize(root.left)
		if zeroBasedPosition < leftSize {
			root = root.left
		} else if zeroBasedPosition == leftSize {
			return root
		} else {
			zeroBasedPosition -= leftSize + 1
			root = root.right
		}
	}
	return nil
}

func rankPriority(joinOrder uint64) uint64 {
	value := joinOrder + 0x9e3779b97f4a7c15
	value = (value ^ (value >> 30)) * 0xbf58476d1ce4e5b9
	value = (value ^ (value >> 27)) * 0x94d049bb133111eb
	return value ^ (value >> 31)
}

// participantState is one damage record plus its join order and settlement
// state. The rank node is embedded so ordinary inserts allocate no tree node.
type participantState struct {
	record    DamageRecord
	joinOrder uint64
	settled   bool
	award     Award
	rank      rankNode
}

// bossState contains one boss, its participants and its ranking index.
type bossState struct {
	boss         Boss
	participants map[string]*participantState
	joins        []*participantState
	rankRoot     *rankNode
	settledCount int
	rewardsTotal int
}

// WorldBossDamageLedger arbitrates boss records, participant damage, the
// ranking index and settlement awards over one shared generation and sequence.
type WorldBossDamageLedger struct {
	cfg BossConfig

	mu         sync.RWMutex
	generation uint64
	sequence   uint64
	bosses     map[string]*bossState
	bossOrder  []string
	cursors    map[string]int
	awards     []Award
	stats      BossStats
}

// NewWorldBossDamageLedger builds a usable, empty season with the given
// bounds. The ledger starts at generation 1.
func NewWorldBossDamageLedger(cfg BossConfig) *WorldBossDamageLedger {
	return &WorldBossDamageLedger{
		cfg:        cfg,
		generation: 1,
		bosses:     make(map[string]*bossState),
		cursors:    make(map[string]int),
		stats:      BossStats{Generation: 1},
	}
}

// Config returns the bounds the season was built with.
func (l *WorldBossDamageLedger) Config() BossConfig {
	l.mu.RLock()
	defer l.mu.RUnlock()
	return l.cfg
}

// Configure replaces the bounds, advances the generation and leaves every boss
// and participant in place. Invalid bounds are rejected unchanged.
func (l *WorldBossDamageLedger) Configure(cfg BossConfig) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !validBossConfig(cfg) {
		l.stats.Rejected++
		return ErrInvalidArgument
	}
	l.cfg = cfg
	l.generation++
	l.stats.Generation = l.generation
	return nil
}

// Generation reports the current book generation. Configure advances it.
func (l *WorldBossDamageLedger) Generation() uint64 {
	l.mu.RLock()
	defer l.mu.RUnlock()
	return l.generation
}

func (l *WorldBossDamageLedger) rejectLocked(err error) error {
	l.stats.Rejected++
	return err
}

func (l *WorldBossDamageLedger) nextSequenceLocked() uint64 {
	l.sequence++
	return l.sequence
}

func (b *bossState) insertRank(p *participantState) {
	p.rank.key = rankKey{damage: p.record.Damage, joinOrder: p.joinOrder}
	p.rank.priority = rankPriority(p.joinOrder)
	p.rank.left = nil
	p.rank.right = nil
	p.rank.parent = nil
	p.rank.size = 1
	p.rank.owner = p
	b.rankRoot = rankInsert(b.rankRoot, &p.rank)
	if b.rankRoot != nil {
		b.rankRoot.parent = nil
	}
}

func (b *bossState) updateRank(p *participantState) {
	b.rankRoot = rankRemove(b.rankRoot, p.rank.key)
	if b.rankRoot != nil {
		b.rankRoot.parent = nil
	}
	p.rank.key = rankKey{damage: p.record.Damage, joinOrder: p.joinOrder}
	p.rank.priority = rankPriority(p.joinOrder)
	p.rank.left = nil
	p.rank.right = nil
	p.rank.parent = nil
	p.rank.size = 1
	p.rank.owner = p
	b.rankRoot = rankInsert(b.rankRoot, &p.rank)
	if b.rankRoot != nil {
		b.rankRoot.parent = nil
	}
}

// RegisterBoss registers one open boss with its hit points and reward share.
// The identifier must be new and the boss table must have room.
func (l *WorldBossDamageLedger) RegisterBoss(req BossRequest) (Boss, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	if req.BossID == "" || req.MaxHP <= 0 || req.RewardUnits <= 0 {
		return Boss{}, l.rejectLocked(ErrInvalidArgument)
	}
	if _, exists := l.bosses[req.BossID]; exists {
		return Boss{}, l.rejectLocked(ErrBossExists)
	}
	if len(l.bossOrder) >= l.cfg.MaxBosses {
		return Boss{}, l.rejectLocked(ErrBossLimit)
	}

	sequence := l.nextSequenceLocked()
	boss := Boss{
		BossID:      req.BossID,
		MaxHP:       req.MaxHP,
		HP:          req.MaxHP,
		State:       BossOpen,
		RewardUnits: req.RewardUnits,
		Sequence:    sequence,
		Generation:  l.generation,
	}
	state := &bossState{
		boss:         boss,
		participants: make(map[string]*participantState),
	}
	l.bosses[req.BossID] = state
	l.bossOrder = append(l.bossOrder, req.BossID)
	l.stats.Registered++
	l.stats.Bosses = len(l.bossOrder)
	l.stats.Generation = l.generation
	return boss, nil
}

// Boss reports one registered boss.
func (l *WorldBossDamageLedger) Boss(bossID string) (Boss, bool) {
	l.mu.RLock()
	defer l.mu.RUnlock()
	state, ok := l.bosses[bossID]
	if !ok {
		return Boss{}, false
	}
	return state.boss, true
}

// Bosses reports registered bosses in registration order, at most limit of them.
// A non-positive limit reports no boss.
func (l *WorldBossDamageLedger) Bosses(limit int) []Boss {
	l.mu.RLock()
	defer l.mu.RUnlock()
	if limit <= 0 || len(l.bossOrder) == 0 {
		return nil
	}
	count := len(l.bossOrder)
	if limit < count {
		count = limit
	}
	result := make([]Boss, 0, count)
	for index := 0; index < count; index++ {
		result = append(result, l.bosses[l.bossOrder[index]].boss)
	}
	return result
}

// BossCount reports how many bosses are registered.
func (l *WorldBossDamageLedger) BossCount() int {
	l.mu.RLock()
	defer l.mu.RUnlock()
	return len(l.bossOrder)
}

// Hit adds one damage record to one boss on behalf of one player. The player
// joins the boss on its first hit, the damage must fit the configured hit
// limit and the player must stay within the damage cap. The boss is defeated
// when its hit points reach zero.
func (l *WorldBossDamageLedger) Hit(bossID, playerID string, damage int) (DamageRecord, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	if bossID == "" || playerID == "" || damage <= 0 {
		return DamageRecord{}, l.rejectLocked(ErrInvalidArgument)
	}
	if damage > l.cfg.MaxHitDamage {
		return DamageRecord{}, l.rejectLocked(ErrInvalidArgument)
	}

	boss, ok := l.bosses[bossID]
	if !ok {
		return DamageRecord{}, l.rejectLocked(ErrBossMissing)
	}
	if boss.boss.State == BossDefeated {
		return DamageRecord{}, l.rejectLocked(ErrBossClosed)
	}

	participant, exists := boss.participants[playerID]
	if !exists {
		if len(boss.joins) >= l.cfg.MaxParticipants {
			return DamageRecord{}, l.rejectLocked(ErrParticipantLimit)
		}
		if damage > l.cfg.DamageCap {
			return DamageRecord{}, l.rejectLocked(ErrDamageCap)
		}

		sequence := l.nextSequenceLocked()
		participant = &participantState{
			record: DamageRecord{
				BossID:     bossID,
				PlayerID:   playerID,
				Damage:     damage,
				Hits:       1,
				Sequence:   sequence,
				Generation: l.generation,
			},
			joinOrder: sequence,
		}
		boss.participants[playerID] = participant
		boss.joins = append(boss.joins, participant)
		boss.insertRank(participant)
		boss.boss.Participants = len(boss.joins)
		l.stats.Participants++
	} else {
		if participant.record.Damage+damage > l.cfg.DamageCap {
			return DamageRecord{}, l.rejectLocked(ErrDamageCap)
		}
		participant.record.Damage += damage
		participant.record.Hits++
		participant.record.Generation = l.generation
		boss.updateRank(participant)
	}

	boss.boss.TotalDamage += damage
	remainingHP := boss.boss.MaxHP - boss.boss.TotalDamage
	if remainingHP <= 0 {
		boss.boss.HP = 0
		boss.boss.State = BossDefeated
	} else {
		boss.boss.HP = remainingHP
		boss.boss.State = BossOpen
	}

	l.stats.Damage += damage
	l.stats.Hits++
	l.stats.Generation = l.generation
	return participant.record, nil
}

// Damage reports the damage one player dealt to one boss.
func (l *WorldBossDamageLedger) Damage(bossID, playerID string) (DamageRecord, bool) {
	l.mu.RLock()
	defer l.mu.RUnlock()
	boss, ok := l.bosses[bossID]
	if !ok {
		return DamageRecord{}, false
	}
	participant, ok := boss.participants[playerID]
	if !ok {
		return DamageRecord{}, false
	}
	return participant.record, true
}

// Ranking reports the participants with the most damage, ties broken by join
// order, at most limit of them. A non-positive limit reports no standing.
func (l *WorldBossDamageLedger) Ranking(bossID string, limit int) []Standing {
	l.mu.RLock()
	defer l.mu.RUnlock()
	boss, ok := l.bosses[bossID]
	if !ok || limit <= 0 || len(boss.joins) == 0 {
		return nil
	}

	result := make([]Standing, 0, min(limit, len(boss.joins)))
	stack := make([]*rankNode, 0, 32)
	current := boss.rankRoot
	position := 0
	for current != nil || len(stack) > 0 {
		for current != nil {
			stack = append(stack, current)
			current = current.left
		}
		current = stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		position++
		participant := current.owner
		result = append(result, Standing{
			BossID:     bossID,
			PlayerID:   participant.record.PlayerID,
			Position:   position,
			Damage:     participant.record.Damage,
			Generation: l.generation,
		})
		if position >= limit {
			break
		}
		current = current.right
	}
	return result
}

// Rank reports the standing of one participant.
func (l *WorldBossDamageLedger) Rank(bossID, playerID string) (Standing, bool) {
	l.mu.RLock()
	defer l.mu.RUnlock()
	boss, ok := l.bosses[bossID]
	if !ok {
		return Standing{}, false
	}
	participant, ok := boss.participants[playerID]
	if !ok {
		return Standing{}, false
	}
	position := rankPositionOf(&participant.rank)
	return Standing{
		BossID:     bossID,
		PlayerID:   playerID,
		Position:   position,
		Damage:     participant.record.Damage,
		Generation: l.generation,
	}, true
}

// ParticipantCount reports how many players joined one boss.
func (l *WorldBossDamageLedger) ParticipantCount(bossID string) int {
	l.mu.RLock()
	defer l.mu.RUnlock()
	boss, ok := l.bosses[bossID]
	if !ok {
		return 0
	}
	return len(boss.joins)
}

func (l *WorldBossDamageLedger) grantAwardLocked(boss *bossState, participant *participantState) Award {
	l.sequence++
	position := rankPositionOf(&participant.rank)
	award := Award{
		BossID:      boss.boss.BossID,
		PlayerID:    participant.record.PlayerID,
		RewardUnits: boss.boss.RewardUnits,
		Position:    position,
		Sequence:    l.sequence,
		Generation:  l.generation,
	}
	participant.settled = true
	participant.award = award
	boss.settledCount++
	boss.rewardsTotal += award.RewardUnits
	l.awards = append(l.awards, award)
	l.stats.Awards++
	l.stats.RewardUnits += award.RewardUnits
	l.stats.SettledTotal++
	l.stats.Generation = l.generation
	return award
}

// SettlePlayer pays the settlement share of one participant exactly once. The
// boss must be defeated. The settlement check and the settlement write are
// one atomic step under the ledger lock.
func (l *WorldBossDamageLedger) SettlePlayer(bossID, playerID string) (Award, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	if bossID == "" || playerID == "" {
		return Award{}, l.rejectLocked(ErrInvalidArgument)
	}
	boss, ok := l.bosses[bossID]
	if !ok {
		return Award{}, l.rejectLocked(ErrBossMissing)
	}
	if boss.boss.State != BossDefeated {
		return Award{}, l.rejectLocked(ErrBossNotDefeated)
	}
	participant, ok := boss.participants[playerID]
	if !ok {
		return Award{}, l.rejectLocked(ErrParticipantMissing)
	}
	if participant.settled {
		return Award{}, l.rejectLocked(ErrAlreadySettled)
	}
	return l.grantAwardLocked(boss, participant), nil
}

// Settle pays the unsettled participants of one defeated boss in ranking
// order. One pass inspects at most the configured budget, capped at 32
// records, and resumes where the previous pass stopped.
func (l *WorldBossDamageLedger) Settle(bossID string) (SettleReport, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	if bossID == "" {
		return SettleReport{}, l.rejectLocked(ErrInvalidArgument)
	}
	boss, ok := l.bosses[bossID]
	if !ok {
		return SettleReport{}, l.rejectLocked(ErrBossMissing)
	}
	if boss.boss.State != BossDefeated {
		return SettleReport{}, l.rejectLocked(ErrBossNotDefeated)
	}

	configuredBudget := l.cfg.SettleBudget
	if configuredBudget <= 0 {
		return SettleReport{Generation: l.generation}, l.rejectLocked(ErrInvalidArgument)
	}
	budget := configuredBudget
	if budget > maxSettleInspectRecords {
		budget = maxSettleInspectRecords
	}

	participantCount := len(boss.joins)
	cursor := l.cursors[bossID]
	if cursor < 0 || cursor > participantCount {
		cursor = 0
	}
	if cursor == participantCount {
		cursor = 0
	}
	end := cursor + budget
	if end < cursor || end > participantCount {
		end = participantCount
	}

	report := SettleReport{
		Examined:   end - cursor,
		Generation: l.generation,
	}
	for position := cursor; position < end; position++ {
		node := rankKth(boss.rankRoot, position)
		if node == nil || node.owner == nil {
			return SettleReport{}, ErrBadSnapshot
		}
		participant := node.owner
		if participant.settled {
			report.Retained++
			continue
		}
		l.grantAwardLocked(boss, participant)
		report.Settled++
	}

	l.cursors[bossID] = end
	if l.cursors[bossID] >= participantCount {
		l.cursors[bossID] = 0
	}
	report.BudgetLeft = configuredBudget - report.Examined
	if report.BudgetLeft < 0 {
		report.BudgetLeft = 0
	}
	return report, nil
}

// Award reports the settlement award of one participant.
func (l *WorldBossDamageLedger) Award(bossID, playerID string) (Award, bool) {
	l.mu.RLock()
	defer l.mu.RUnlock()
	boss, ok := l.bosses[bossID]
	if !ok {
		return Award{}, false
	}
	participant, ok := boss.participants[playerID]
	if !ok || !participant.settled {
		return Award{}, false
	}
	return participant.award, true
}

// Settled reports how many participants of one boss were already paid.
func (l *WorldBossDamageLedger) Settled(bossID string) int {
	l.mu.RLock()
	defer l.mu.RUnlock()
	boss, ok := l.bosses[bossID]
	if !ok {
		return 0
	}
	return boss.settledCount
}

// RewardsTotal reports the reward units one boss already paid.
func (l *WorldBossDamageLedger) RewardsTotal(bossID string) int {
	l.mu.RLock()
	defer l.mu.RUnlock()
	boss, ok := l.bosses[bossID]
	if !ok {
		return 0
	}
	return boss.rewardsTotal
}

// DamageCapLeft reports the damage one existing participant may still deal to
// one boss under the current configured cumulative cap.
func (l *WorldBossDamageLedger) DamageCapLeft(bossID, playerID string) int {
	l.mu.RLock()
	defer l.mu.RUnlock()
	boss, ok := l.bosses[bossID]
	if !ok {
		return 0
	}
	participant, ok := boss.participants[playerID]
	if !ok {
		return 0
	}
	left := l.cfg.DamageCap - participant.record.Damage
	if left < 0 {
		return 0
	}
	return left
}

// TotalDamage reports the damage every participant dealt to one boss.
func (l *WorldBossDamageLedger) TotalDamage(bossID string) int {
	l.mu.RLock()
	defer l.mu.RUnlock()
	boss, ok := l.bosses[bossID]
	if !ok {
		return 0
	}
	return boss.boss.TotalDamage
}

// Stats reports the counters of the season.
func (l *WorldBossDamageLedger) Stats() BossStats {
	l.mu.RLock()
	defer l.mu.RUnlock()
	return l.stats
}

// Snapshot exports the season as opaque bytes.
func (l *WorldBossDamageLedger) Snapshot() ([]byte, error) {
	l.mu.RLock()
	defer l.mu.RUnlock()

	snapshot := worldBossSnapshot{
		Version:      worldBossSnapshotVersion,
		Config:       l.cfg,
		Generation:   l.generation,
		Sequence:     l.sequence,
		Bosses:       make([]Boss, 0, len(l.bossOrder)),
		Participants: make([]DamageRecord, 0),
		Awards:       append([]Award(nil), l.awards...),
		Cursors:      make(map[string]int, len(l.cursors)),
		Stats:        l.stats,
	}
	for bossID, cursor := range l.cursors {
		snapshot.Cursors[bossID] = cursor
	}
	for _, bossID := range l.bossOrder {
		boss := l.bosses[bossID]
		snapshot.Bosses = append(snapshot.Bosses, boss.boss)
		for _, participant := range boss.joins {
			snapshot.Participants = append(snapshot.Participants, participant.record)
		}
	}
	return marshalWorldBossSnapshot(snapshot)
}

// Restore replaces the whole season state with one snapshot atomically. The
// snapshot carries its own bounds. A rejected payload leaves the live ledger
// untouched.
func (l *WorldBossDamageLedger) Restore(data []byte) error {
	var snapshot worldBossSnapshot
	if err := json.Unmarshal(data, &snapshot); err != nil {
		return ErrBadSnapshot
	}
	restored, err := buildWorldBossSnapshot(&snapshot)
	if err != nil {
		return err
	}

	l.mu.Lock()
	defer l.mu.Unlock()
	l.cfg = restored.cfg
	l.generation = restored.generation
	l.sequence = restored.sequence
	l.bosses = restored.bosses
	l.bossOrder = restored.bossOrder
	l.cursors = restored.cursors
	l.awards = restored.awards
	l.stats = restored.stats
	return nil
}

// worldBossSnapshot is the serialized form written by Snapshot. It stays
// unexported so callers cannot address the internal ranking index or the
// settlement cursors directly.
type worldBossSnapshot struct {
	Version      int
	Config       BossConfig
	Generation   uint64
	Sequence     uint64
	Bosses       []Boss
	Participants []DamageRecord
	Awards       []Award
	Cursors      map[string]int
	Stats        BossStats
}

// validBossConfig reports whether the bounds are usable.
func validBossConfig(cfg BossConfig) bool {
	return cfg.MaxBosses > 0 &&
		cfg.MaxParticipants > 0 &&
		cfg.MaxHitDamage > 0 &&
		cfg.DamageCap > 0 &&
		cfg.SettleBudget > 0
}

// marshalWorldBossSnapshot encodes a snapshot.
func marshalWorldBossSnapshot(snap worldBossSnapshot) ([]byte, error) {
	return json.Marshal(snap)
}

func buildWorldBossSnapshot(snapshot *worldBossSnapshot) (*WorldBossDamageLedger, error) {
	if snapshot == nil || snapshot.Version != worldBossSnapshotVersion ||
		!validBossConfig(snapshot.Config) || snapshot.Generation == 0 {
		return nil, ErrBadSnapshot
	}

	next := NewWorldBossDamageLedger(snapshot.Config)
	next.generation = snapshot.Generation
	next.sequence = snapshot.Sequence
	next.cursors = make(map[string]int, len(snapshot.Cursors))
	for bossID, cursor := range snapshot.Cursors {
		next.cursors[bossID] = cursor
	}

	seenSequences := make(map[uint64]struct{})
	claimSequence := func(sequence uint64) bool {
		if sequence == 0 || sequence > snapshot.Sequence {
			return false
		}
		if _, exists := seenSequences[sequence]; exists {
			return false
		}
		seenSequences[sequence] = struct{}{}
		return true
	}

	for _, boss := range snapshot.Bosses {
		if boss.BossID == "" || boss.MaxHP <= 0 || boss.HP < 0 ||
			boss.RewardUnits <= 0 || boss.Sequence == 0 || boss.Generation == 0 ||
			boss.TotalDamage < 0 || boss.Participants < 0 {
			return nil, ErrBadSnapshot
		}
		if boss.State != BossOpen && boss.State != BossDefeated {
			return nil, ErrBadSnapshot
		}
		if boss.Generation > snapshot.Generation || !claimSequence(boss.Sequence) {
			return nil, ErrBadSnapshot
		}
		if _, exists := next.bosses[boss.BossID]; exists {
			return nil, ErrBadSnapshot
		}
		if boss.State == BossOpen {
			if boss.HP <= 0 || boss.HP != boss.MaxHP-boss.TotalDamage {
				return nil, ErrBadSnapshot
			}
		} else if boss.HP != 0 || boss.TotalDamage < boss.MaxHP {
			return nil, ErrBadSnapshot
		}

		next.bosses[boss.BossID] = &bossState{
			boss:         boss,
			participants: make(map[string]*participantState),
		}
		next.bossOrder = append(next.bossOrder, boss.BossID)
	}

	for bossID, cursor := range next.cursors {
		if _, ok := next.bosses[bossID]; !ok || cursor < 0 {
			return nil, ErrBadSnapshot
		}
	}

	totalParticipants := 0
	totalDamage := 0
	var totalHits int64
	for _, record := range snapshot.Participants {
		if record.BossID == "" || record.PlayerID == "" || record.Damage <= 0 ||
			record.Hits <= 0 || record.Sequence == 0 || record.Generation == 0 {
			return nil, ErrBadSnapshot
		}
		if record.Generation > snapshot.Generation || !claimSequence(record.Sequence) {
			return nil, ErrBadSnapshot
		}
		boss, ok := next.bosses[record.BossID]
		if !ok {
			return nil, ErrBadSnapshot
		}
		if _, exists := boss.participants[record.PlayerID]; exists {
			return nil, ErrBadSnapshot
		}
		if len(boss.joins) >= snapshot.Config.MaxParticipants {
			return nil, ErrBadSnapshot
		}

		participant := &participantState{
			record:    record,
			joinOrder: record.Sequence,
		}
		boss.participants[record.PlayerID] = participant
		boss.joins = append(boss.joins, participant)
		boss.insertRank(participant)
		totalParticipants++
		totalDamage += record.Damage
		totalHits += int64(record.Hits)
	}

	rewardUnitsPaid := 0
	var settledTotal int64
	for _, award := range snapshot.Awards {
		if award.BossID == "" || award.PlayerID == "" || award.RewardUnits <= 0 ||
			award.Position <= 0 || award.Sequence == 0 || award.Generation == 0 {
			return nil, ErrBadSnapshot
		}
		if award.Generation > snapshot.Generation || !claimSequence(award.Sequence) {
			return nil, ErrBadSnapshot
		}
		boss, ok := next.bosses[award.BossID]
		if !ok {
			return nil, ErrBadSnapshot
		}
		participant, ok := boss.participants[award.PlayerID]
		if !ok || participant.settled {
			return nil, ErrBadSnapshot
		}
		if award.RewardUnits != boss.boss.RewardUnits {
			return nil, ErrBadSnapshot
		}
		position := rankPositionOf(&participant.rank)
		if award.Position != position {
			return nil, ErrBadSnapshot
		}

		participant.settled = true
		participant.award = award
		boss.settledCount++
		boss.rewardsTotal += award.RewardUnits
		next.awards = append(next.awards, award)
		rewardUnitsPaid += award.RewardUnits
		settledTotal++
	}

	for _, bossID := range next.bossOrder {
		boss := next.bosses[bossID]
		if boss.boss.Participants != len(boss.joins) {
			return nil, ErrBadSnapshot
		}
		bossTotalDamage := 0
		for _, participant := range boss.joins {
			bossTotalDamage += participant.record.Damage
		}
		if boss.boss.TotalDamage != bossTotalDamage {
			return nil, ErrBadSnapshot
		}
		cursor := next.cursors[bossID]
		if cursor > len(boss.joins) {
			return nil, ErrBadSnapshot
		}
		if cursor == len(boss.joins) {
			next.cursors[bossID] = 0
		}
	}

	stats := snapshot.Stats
	if stats.Generation != snapshot.Generation ||
		stats.Bosses != len(next.bossOrder) ||
		stats.Participants != totalParticipants ||
		stats.Damage != totalDamage ||
		stats.Awards != len(next.awards) ||
		stats.RewardUnits != rewardUnitsPaid ||
		stats.Registered != int64(len(next.bossOrder)) ||
		stats.Hits != totalHits ||
		stats.SettledTotal != settledTotal ||
		stats.Rejected < 0 {
		return nil, ErrBadSnapshot
	}
	stats.Generation = snapshot.Generation
	next.stats = stats
	return next, nil
}
