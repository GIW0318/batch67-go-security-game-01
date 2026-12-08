package task

import (
	"encoding/json"
	"errors"
	"math"
	"sort"
	"sync"
)

var (
	// ErrInvalidConfig 表示扇区与倍率配置不满足约束。
	ErrInvalidConfig = errors.New("backstab_sector_judge: invalid config")
	// ErrAlreadyRegistered 表示参战者编号已经登记。
	ErrAlreadyRegistered = errors.New("backstab_sector_judge: already registered")
	// ErrInvalidFacing 表示朝向向量为零向量或非有限值。
	ErrInvalidFacing = errors.New("backstab_sector_judge: invalid facing")
	// ErrUnknownCombatant 表示参战者编号未登记。
	ErrUnknownCombatant = errors.New("backstab_sector_judge: unknown combatant")
	// ErrOutOfOrder 表示命中序号重复或倒退。
	ErrOutOfOrder = errors.New("backstab_sector_judge: out-of-order hit sequence")
	// ErrBadSnapshot 表示快照为空或无法解析。
	ErrBadSnapshot = errors.New("backstab_sector_judge: bad snapshot")
)

const (
	// snapshotVersion 是 Snapshot 序列化结构的版本号。
	snapshotVersion = 1
	// rearAngleEpsDeg 是扇区边界判定的数值容差（度），保证恰在边界上的命中按配置口径计入。
	rearAngleEpsDeg = 1e-9
)

// SectorConfig 描述背后扇区、背刺倍率、仇恨转移与免疫类别。
type SectorConfig struct {
	RearSectorDegrees     int      `json:"rear_sector_degrees"`
	BackstabPercent       int      `json:"backstab_percent"`
	ThreatTransferPercent int      `json:"threat_transfer_percent"`
	ThreatBoostPercent    int      `json:"threat_boost_percent"`
	ThreatBoostFrames     int      `json:"threat_boost_frames"`
	ImmunityCategories    []string `json:"immunity_categories"`
}

// Facing 是二维朝向向量。
type Facing struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
}

// Point 是二维坐标。
type Point struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
}

// Combatant 是参与背刺判定的参战者。
type Combatant struct {
	ID           string `json:"id"`
	Pos          Point  `json:"pos"`
	Facing       Facing `json:"facing"`
	Category     string `json:"category"`
	Threat       int    `json:"threat"`
	ThreatImmune bool   `json:"threat_immune"`
}

// HitRequest 是一次近战命中输入。
type HitRequest struct {
	Seq        int    `json:"seq"`
	AttackerID string `json:"attacker_id"`
	TargetID   string `json:"target_id"`
	HitPoint   Point  `json:"hit_point"`
	BaseDamage int    `json:"base_damage"`
}

// HitOutcome 是一次命中的裁定结果。
type HitOutcome struct {
	Seq            int    `json:"seq"`
	AttackerID     string `json:"attacker_id"`
	TargetID       string `json:"target_id"`
	Backstab       bool   `json:"backstab"`
	Immune         bool   `json:"immune"`
	Damage         int    `json:"damage"`
	Multiplier     int    `json:"multiplier"`
	ThreatTransfer int    `json:"threat_transfer"`
	Recorded       bool   `json:"recorded"`
}

// BackstabRecord 是背刺事件的绝对记录。
type BackstabRecord struct {
	Seq            int    `json:"seq"`
	AttackerID     string `json:"attacker_id"`
	TargetID       string `json:"target_id"`
	Damage         int    `json:"damage"`
	Multiplier     int    `json:"multiplier"`
	Immune         bool   `json:"immune"`
	ThreatTransfer int    `json:"threat_transfer"`
	Tick           int    `json:"tick"`
}

// BackstabStats 汇总命中、背刺与仇恨转移统计。
type BackstabStats struct {
	Hits                   int `json:"hits"`
	Backstabs              int `json:"backstabs"`
	ImmuneBackstabs        int `json:"immune_backstabs"`
	ThreatTransferredTotal int `json:"threat_transferred_total"`
}

// boostToken 是单次背刺产生的限时仇恨增量；到期时按入账时的精确增量扣回。
type boostToken struct {
	FramesLeft int `json:"frames_left"`
	Extra      int `json:"extra"`
}

// snapshotData 是 Snapshot 的绝对序列化结构：记录与仇恨均为命中瞬间冻结值，
// 恢复后不会按当前朝向重新扇区判定。
type snapshotData struct {
	Version    int                     `json:"version"`
	Config     SectorConfig            `json:"config"`
	Tick       int                     `json:"tick"`
	LastSeq    int                     `json:"last_seq"`
	Combatants map[string]*Combatant   `json:"combatants"`
	Records    []BackstabRecord        `json:"records"`
	Boosts     map[string][]boostToken `json:"boosts"`
	Stats      BackstabStats           `json:"stats"`
}

// BackstabSectorJudge 维护朝向快照、背刺扇区与仇恨权重。
type BackstabSectorJudge struct {
	mu         sync.Mutex
	cfg        SectorConfig
	tick       int
	lastSeq    int
	combatants map[string]*Combatant
	records    []BackstabRecord
	boosts     map[string][]boostToken
	recordSeq  map[int]int
	stats      BackstabStats
}

// NewBackstabSectorJudge 校验配置并创建背刺扇区裁定器。
func NewBackstabSectorJudge(cfg SectorConfig) (*BackstabSectorJudge, error) {
	if err := validateConfig(cfg); err != nil {
		return nil, err
	}
	return &BackstabSectorJudge{
		cfg:        cloneConfig(cfg),
		combatants: make(map[string]*Combatant),
		boosts:     make(map[string][]boostToken),
		recordSeq:  make(map[int]int),
	}, nil
}

// Config 返回当前配置的深副本。
func (j *BackstabSectorJudge) Config() SectorConfig {
	j.mu.Lock()
	defer j.mu.Unlock()
	return cloneConfig(j.cfg)
}

// Register 登记一名参战者。
func (j *BackstabSectorJudge) Register(c Combatant) error {
	if !validFacing(c.Facing) {
		return ErrInvalidFacing
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	if _, exists := j.combatants[c.ID]; exists {
		return ErrAlreadyRegistered
	}
	c.Facing = normalizeFacing(c.Facing)
	combatant := c
	j.combatants[c.ID] = &combatant
	return nil
}

// SetFacing 更新已登记参战者的朝向；只影响此后命中的快照，不改写已裁定结果。
func (j *BackstabSectorJudge) SetFacing(id string, facing Facing) error {
	if !validFacing(facing) {
		return ErrInvalidFacing
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	combatant, ok := j.combatants[id]
	if !ok {
		return ErrUnknownCombatant
	}
	combatant.Facing = normalizeFacing(facing)
	return nil
}

// SetPosition 更新已登记参战者的位置。
func (j *BackstabSectorJudge) SetPosition(id string, pos Point) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	combatant, ok := j.combatants[id]
	if !ok {
		return ErrUnknownCombatant
	}
	combatant.Pos = pos
	return nil
}

// SubmitHit 按命中瞬间的朝向快照裁定单次命中。
func (j *BackstabSectorJudge) SubmitHit(req HitRequest) (HitOutcome, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	outcomes, err := j.submitLocked([]HitRequest{req})
	if err != nil {
		return HitOutcome{}, err
	}
	return outcomes[0], nil
}

// SubmitFrame 按序号升序裁定同帧多次命中；整批在一次调用内完成，
// 先排序与整单校验，再逐条使用各自目标的命中瞬间朝向快照裁定。
func (j *BackstabSectorJudge) SubmitFrame(hits []HitRequest) ([]HitOutcome, error) {
	if len(hits) == 0 {
		return []HitOutcome{}, nil
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.submitLocked(hits)
}

// Record 按命中序号查询背刺记录（返回冻结副本）。
func (j *BackstabSectorJudge) Record(seq int) (BackstabRecord, bool) {
	j.mu.Lock()
	defer j.mu.Unlock()
	index, ok := j.recordSeq[seq]
	if !ok {
		return BackstabRecord{}, false
	}
	return j.records[index], true
}

// Records 返回按序号排列的背刺记录副本。
func (j *BackstabSectorJudge) Records() []BackstabRecord {
	j.mu.Lock()
	defer j.mu.Unlock()
	records := make([]BackstabRecord, len(j.records))
	copy(records, j.records)
	return records
}

// ThreatOf 返回参战者当前仇恨值；未登记编号返回 0。
func (j *BackstabSectorJudge) ThreatOf(id string) int {
	j.mu.Lock()
	defer j.mu.Unlock()
	combatant, ok := j.combatants[id]
	if !ok {
		return 0
	}
	return combatant.Threat
}

// Advance 递减限时仇恨权重剩余帧；到期的增量按入账时的精确增量扣回。
func (j *BackstabSectorJudge) Advance(frames int) {
	if frames <= 0 {
		return
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	j.tick += frames
	for attackerID, tokens := range j.boosts {
		kept := make([]boostToken, 0, len(tokens))
		for _, token := range tokens {
			token.FramesLeft -= frames
			if token.FramesLeft <= 0 {
				if combatant := j.combatants[attackerID]; combatant != nil {
					combatant.Threat -= token.Extra
					if combatant.Threat < 0 {
						combatant.Threat = 0
					}
				}
				continue
			}
			kept = append(kept, token)
		}
		if len(kept) == 0 {
			delete(j.boosts, attackerID)
		} else {
			j.boosts[attackerID] = kept
		}
	}
}

// Stats 返回背刺统计副本。
func (j *BackstabSectorJudge) Stats() BackstabStats {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.stats
}

// Snapshot 输出包含朝向、仇恨与记录的绝对快照。
func (j *BackstabSectorJudge) Snapshot() ([]byte, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	snap := snapshotData{
		Version:    snapshotVersion,
		Config:     cloneConfig(j.cfg),
		Tick:       j.tick,
		LastSeq:    j.lastSeq,
		Combatants: j.combatants,
		Records:    j.records,
		Boosts:     j.boosts,
		Stats:      j.stats,
	}
	data, err := json.Marshal(snap)
	if err != nil {
		return nil, ErrBadSnapshot
	}
	return data, nil
}

// Restore 用快照整体替换状态；解码与校验全部通过后才在锁内切换，失败保持原状态不变。
func (j *BackstabSectorJudge) Restore(data []byte) error {
	var snap snapshotData
	if err := json.Unmarshal(data, &snap); err != nil {
		return ErrBadSnapshot
	}
	if snap.Version != snapshotVersion || !configRestorable(snap.Config) {
		return ErrBadSnapshot
	}
	if snap.Combatants == nil {
		snap.Combatants = make(map[string]*Combatant)
	}
	for _, combatant := range snap.Combatants {
		if combatant == nil || !validFacing(combatant.Facing) {
			return ErrBadSnapshot
		}
		combatant.Facing = normalizeFacing(combatant.Facing)
	}
	if snap.Records == nil {
		snap.Records = make([]BackstabRecord, 0)
	}
	recordIndex := make(map[int]int, len(snap.Records))
	for index, record := range snap.Records {
		if _, duplicated := recordIndex[record.Seq]; duplicated {
			return ErrBadSnapshot
		}
		recordIndex[record.Seq] = index
	}
	if snap.Boosts == nil {
		snap.Boosts = make(map[string][]boostToken)
	}

	j.mu.Lock()
	defer j.mu.Unlock()
	j.cfg = cloneConfig(snap.Config)
	j.tick = snap.Tick
	j.lastSeq = snap.LastSeq
	j.combatants = snap.Combatants
	j.records = snap.Records
	j.boosts = snap.Boosts
	j.recordSeq = recordIndex
	j.stats = snap.Stats
	return nil
}

// submitLocked 执行一个已排序批次的整单校验与逐条裁定；调用方必须持有 j.mu。
func (j *BackstabSectorJudge) submitLocked(hits []HitRequest) ([]HitOutcome, error) {
	ordered := make([]HitRequest, len(hits))
	copy(ordered, hits)
	sort.SliceStable(ordered, func(i, k int) bool {
		return ordered[i].Seq < ordered[k].Seq
	})

	// 整单校验：序号链严格递增（含批内重复）且双方参战者均已登记。
	// 任何一条不满足都在任何状态变更之前返回，保证批次原子性。
	previousSeq := j.lastSeq
	for _, hit := range ordered {
		if hit.Seq <= previousSeq {
			return nil, ErrOutOfOrder
		}
		previousSeq = hit.Seq
		if _, ok := j.combatants[hit.AttackerID]; !ok {
			return nil, ErrUnknownCombatant
		}
		if _, ok := j.combatants[hit.TargetID]; !ok {
			return nil, ErrUnknownCombatant
		}
	}

	outcomes := make([]HitOutcome, 0, len(ordered))
	for _, hit := range ordered {
		outcomes = append(outcomes, j.adjudicateLocked(hit))
	}
	j.lastSeq = ordered[len(ordered)-1].Seq
	return outcomes, nil
}

// adjudicateLocked 按当前（= 命中瞬间）状态对单条命中做一次不可变裁定；
// 每条命中都重新读取自己目标的朝向快照，绝不沿用上一条命中的快照。
func (j *BackstabSectorJudge) adjudicateLocked(hit HitRequest) HitOutcome {
	target := j.combatants[hit.TargetID]
	attacker := j.combatants[hit.AttackerID]

	rear, _ := rearSectorHit(target.Facing, target.Pos, hit.HitPoint, j.cfg.RearSectorDegrees)
	categoryImmune := rear && containsCategory(target.Category, j.cfg.ImmunityCategories)

	outcome := HitOutcome{
		Seq:        hit.Seq,
		AttackerID: hit.AttackerID,
		TargetID:   hit.TargetID,
		Backstab:   rear,
		Immune:     categoryImmune,
		Multiplier: 100,
		Damage:     hit.BaseDamage,
		Recorded:   false,
	}
	j.stats.Hits++

	if !rear {
		return outcome
	}

	j.stats.Backstabs++
	if categoryImmune {
		j.stats.ImmuneBackstabs++
		// 免疫类别：扇区命中成立，但背刺增伤不生效，倍率保持 100。
		outcome.Multiplier = 100
		outcome.Damage = hit.BaseDamage
	} else {
		outcome.Multiplier = j.cfg.BackstabPercent
		outcome.Damage = percentOf(hit.BaseDamage, j.cfg.BackstabPercent)
	}

	transfer := 0
	if !target.ThreatImmune {
		// 仇恨转移以目标当前仇恨为上限：目标侧扣多少，攻击者侧就加多少，两侧严格对称。
		transfer = percentOf(target.Threat, j.cfg.ThreatTransferPercent)
		if transfer > target.Threat {
			transfer = target.Threat
		}
		if transfer < 0 {
			transfer = 0
		}
		target.Threat -= transfer
		attacker.Threat += transfer
		j.stats.ThreatTransferredTotal += transfer

		boostExtra := percentOf(transfer, j.cfg.ThreatBoostPercent)
		if boostExtra > 0 && j.cfg.ThreatBoostFrames > 0 {
			attacker.Threat += boostExtra
			j.boosts[hit.AttackerID] = append(j.boosts[hit.AttackerID], boostToken{
				FramesLeft: j.cfg.ThreatBoostFrames,
				Extra:      boostExtra,
			})
		}
	}
	outcome.ThreatTransfer = transfer

	record := BackstabRecord{
		Seq:            hit.Seq,
		AttackerID:     hit.AttackerID,
		TargetID:       hit.TargetID,
		Damage:         outcome.Damage,
		Multiplier:     outcome.Multiplier,
		Immune:         categoryImmune,
		ThreatTransfer: transfer,
		Tick:           j.tick,
	}
	j.records = append(j.records, record)
	j.recordSeq[hit.Seq] = len(j.records) - 1
	outcome.Recorded = true
	return outcome
}

// validateConfig 校验构造期配置；扇区总角度必须落在可表达背后锥区的范围内，
// 背刺倍率必须是严格增伤（100 表示无倍率，按非法配置拒绝）。
func validateConfig(cfg SectorConfig) error {
	if cfg.RearSectorDegrees < 1 || cfg.RearSectorDegrees > 180 {
		return ErrInvalidConfig
	}
	if cfg.BackstabPercent <= 100 {
		return ErrInvalidConfig
	}
	return nil
}

// configRestorable 校验快照内配置在恢复后仍可用。
func configRestorable(cfg SectorConfig) bool {
	return validateConfig(cfg) == nil
}

func cloneConfig(cfg SectorConfig) SectorConfig {
	clone := cfg
	if cfg.ImmunityCategories != nil {
		clone.ImmunityCategories = append(make([]string, 0, len(cfg.ImmunityCategories)), cfg.ImmunityCategories...)
	}
	return clone
}

func validFacing(f Facing) bool {
	return finiteFloat(f.X) && finiteFloat(f.Y) && (f.X != 0 || f.Y != 0)
}

func finiteFloat(value float64) bool {
	return !math.IsNaN(value) && !math.IsInf(value, 0)
}

func normalizeFacing(f Facing) Facing {
	length := math.Hypot(f.X, f.Y)
	if length == 0 {
		return Facing{X: 1, Y: 0}
	}
	return Facing{X: f.X / length, Y: f.Y / length}
}

func containsCategory(category string, categories []string) bool {
	for _, candidate := range categories {
		if candidate == category {
			return true
		}
	}
	return false
}

// percentOf 返回 value 的 pct% 整数部分（向下取整）；负比例按 0 处理。
func percentOf(value, pct int) int {
	if value <= 0 || pct <= 0 {
		return 0
	}
	return int(int64(value) * int64(pct) / 100)
}

// rearSectorHit 判定接触方向是否落在目标背后锥区内。
// rearDegrees 是背后锥区的总张角：以目标朝向的反方向为中心，半张角为 rearDegrees/2。
// 返回值第二项是接触方向与背后轴的实际偏角（度），供采样与追踪使用。
func rearSectorHit(facing Facing, targetPos Point, hitPoint Point, rearDegrees int) (bool, float64) {
	hitX := hitPoint.X - targetPos.X
	hitY := hitPoint.Y - targetPos.Y
	if !finiteFloat(facing.X) || !finiteFloat(facing.Y) || !finiteFloat(hitX) || !finiteFloat(hitY) {
		return false, math.NaN()
	}
	facingLength := math.Hypot(facing.X, facing.Y)
	hitLength := math.Hypot(hitX, hitY)
	if facingLength == 0 || hitLength == 0 {
		// 零朝向已在登记/更新处拒绝；接触点与目标重合时方向不可解析，按非背刺保守处理。
		return false, math.NaN()
	}
	unitFX := facing.X / facingLength
	unitFY := facing.Y / facingLength
	unitHX := hitX / hitLength
	unitHY := hitY / hitLength

	// 接触方向与“背后轴”（-facing）的夹角余弦。
	cosDeviation := -(unitHX*unitFX + unitHY*unitFY)
	if cosDeviation > 1 {
		cosDeviation = 1
	} else if cosDeviation < -1 {
		cosDeviation = -1
	}
	deviationDegrees := math.Acos(cosDeviation) * 180 / math.Pi
	halfAperture := float64(rearDegrees) / 2
	return deviationDegrees <= halfAperture+rearAngleEpsDeg, deviationDegrees
}
