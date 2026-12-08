package task

import (
	"errors"
	"sync"
)

var (
	errNotImplemented = errors.New("backstab_sector_judge: not implemented")

	// ErrInvalidConfig 表示扇区与倍率配置不满足约束。
	ErrInvalidConfig = errors.New("backstab_sector_judge: invalid config")
	// ErrAlreadyRegistered 表示参战者编号已经登记。
	ErrAlreadyRegistered = errors.New("backstab_sector_judge: already registered")
	// ErrInvalidFacing 表示朝向向量为零向量。
	ErrInvalidFacing = errors.New("backstab_sector_judge: invalid facing")
	// ErrUnknownCombatant 表示参战者编号未登记。
	ErrUnknownCombatant = errors.New("backstab_sector_judge: unknown combatant")
	// ErrOutOfOrder 表示命中序号重复或倒退。
	ErrOutOfOrder = errors.New("backstab_sector_judge: out-of-order hit sequence")
	// ErrBadSnapshot 表示快照为空或无法解析。
	ErrBadSnapshot = errors.New("backstab_sector_judge: bad snapshot")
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

// BackstabSectorJudge 维护朝向快照、背刺扇区与仇恨权重。
type BackstabSectorJudge struct {
	mu         sync.Mutex
	cfg        SectorConfig
	tick       int
	lastSeq    int
	combatants map[string]*Combatant
	records    []BackstabRecord
	boosts     map[string]int
	stats      BackstabStats
}

// NewBackstabSectorJudge 校验配置并创建背刺扇区裁定器。
func NewBackstabSectorJudge(cfg SectorConfig) (*BackstabSectorJudge, error) {
	return nil, errNotImplemented
}

// Config 返回当前配置副本。
func (j *BackstabSectorJudge) Config() SectorConfig {
	return SectorConfig{}
}

// Register 登记一名参战者。
func (j *BackstabSectorJudge) Register(c Combatant) error {
	return errNotImplemented
}

// SetFacing 更新已登记参战者的朝向。
func (j *BackstabSectorJudge) SetFacing(id string, facing Facing) error {
	return errNotImplemented
}

// SetPosition 更新已登记参战者的位置。
func (j *BackstabSectorJudge) SetPosition(id string, pos Point) error {
	return errNotImplemented
}

// SubmitHit 按命中瞬间的朝向快照裁定单次命中。
func (j *BackstabSectorJudge) SubmitHit(req HitRequest) (HitOutcome, error) {
	return HitOutcome{}, errNotImplemented
}

// SubmitFrame 按序号升序裁定同帧多次命中。
func (j *BackstabSectorJudge) SubmitFrame(hits []HitRequest) ([]HitOutcome, error) {
	return nil, errNotImplemented
}

// Record 按命中序号查询背刺记录。
func (j *BackstabSectorJudge) Record(seq int) (BackstabRecord, bool) {
	return BackstabRecord{}, false
}

// Records 返回按序号排列的背刺记录副本。
func (j *BackstabSectorJudge) Records() []BackstabRecord {
	return nil
}

// ThreatOf 返回参战者当前仇恨值。
func (j *BackstabSectorJudge) ThreatOf(id string) int {
	return 0
}

// Advance 递减限时仇恨权重剩余帧。
func (j *BackstabSectorJudge) Advance(frames int) {
}

// Stats 返回背刺统计副本。
func (j *BackstabSectorJudge) Stats() BackstabStats {
	return BackstabStats{}
}

// Snapshot 输出包含朝向、仇恨与记录的绝对快照。
func (j *BackstabSectorJudge) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore 用快照整体替换状态。
func (j *BackstabSectorJudge) Restore(data []byte) error {
	return errNotImplemented
}
