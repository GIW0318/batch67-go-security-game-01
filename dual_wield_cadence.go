package task

import (
	"errors"
	"sync"
)

var (
	errNotImplemented = errors.New("dual_wield_cadence: not implemented")

	// ErrInvalidConfig 表示双持配置不满足约束。
	ErrInvalidConfig = errors.New("dual_wield_cadence: invalid config")
	// ErrHandOccupied 表示目标手已经装备了武器。
	ErrHandOccupied = errors.New("dual_wield_cadence: hand occupied")
	// ErrInvalidWeapon 表示武器编号为空或与另一只手重复。
	ErrInvalidWeapon = errors.New("dual_wield_cadence: invalid weapon")
	// ErrNoWeapon 表示当前没有可用的主手武器。
	ErrNoWeapon = errors.New("dual_wield_cadence: no main weapon")
	// ErrStaggered 表示强制换手时仍处于硬直。
	ErrStaggered = errors.New("dual_wield_cadence: staggered")
	// ErrBadSnapshot 表示快照为空或无法解析。
	ErrBadSnapshot = errors.New("dual_wield_cadence: bad snapshot")
)

// 双手标识。
const (
	HandMain    = "main"
	HandOffhand = "offhand"
)

// DualWieldConfig 描述双持伤害、收招、硬直与耐力参数。
type DualWieldConfig struct {
	MainDamage       int `json:"main_damage"`
	OffhandPercent   int `json:"offhand_percent"`
	WindupFrames     int `json:"windup_frames"`
	RecoveryFrames   int `json:"recovery_frames"`
	StaggerFrames    int `json:"stagger_frames"`
	MaxStaggerFrames int `json:"max_stagger_frames"`
	StaminaPerAttack int `json:"stamina_per_attack"`
}

// WeaponSpec 是装备到某只手的武器描述。
type WeaponSpec struct {
	ID        string `json:"id"`
	Exclusive string `json:"exclusive"`
}

// DualWieldState 是双持交替账的可观察状态。
type DualWieldState struct {
	MainWeapon      string `json:"main_weapon"`
	OffhandWeapon   string `json:"offhand_weapon"`
	CurrentHand     string `json:"current_hand"`
	MainRecovery    int    `json:"main_recovery"`
	OffhandRecovery int    `json:"offhand_recovery"`
	Stagger         int    `json:"stagger"`
	Alternation     int    `json:"alternation"`
	PendingSwitch   bool   `json:"pending_switch"`
}

// AttackInput 是同一帧内提交的一次攻击输入。
type AttackInput struct {
	Seq           int    `json:"seq"`
	Hand          string `json:"hand"`
	GenericEffect string `json:"generic_effect"`
}

// AttackOutcome 是单次攻击输入的接受或拒绝结果。
type AttackOutcome struct {
	Seq      int      `json:"seq"`
	Hand     string   `json:"hand"`
	Accepted bool     `json:"accepted"`
	Damage   int      `json:"damage"`
	Stamina  int      `json:"stamina"`
	Effects  []string `json:"effects"`
	Reason   string   `json:"reason"`
}

// FrameResult 汇总同一帧的结算结果。
type FrameResult struct {
	Outcomes     []AttackOutcome `json:"outcomes"`
	Accepted     int             `json:"accepted"`
	StaminaSpent int             `json:"stamina_spent"`
	Rejected     int             `json:"rejected"`
}

// DualWieldStats 汇总双持攻击与硬直统计。
type DualWieldStats struct {
	Attacks        int `json:"attacks"`
	OffhandAttacks int `json:"offhand_attacks"`
	StaggerTicks   int `json:"stagger_ticks"`
	Rejected       int `json:"rejected"`
}

// DualWieldCadence 维护左右手武器、交替序与收招账。
type DualWieldCadence struct {
	mu              sync.Mutex
	cfg             DualWieldConfig
	mainWeapon      WeaponSpec
	offhandWeapon   WeaponSpec
	currentHand     string
	mainRecovery    int
	offhandRecovery int
	stagger         int
	alternation     int
	pendingSwitch   bool
	stats           DualWieldStats
}

// NewDualWieldCadence 校验配置并创建双持交替账。
func NewDualWieldCadence(cfg DualWieldConfig) (*DualWieldCadence, error) {
	return nil, errNotImplemented
}

// Config 返回当前配置副本。
func (c *DualWieldCadence) Config() DualWieldConfig {
	return DualWieldConfig{}
}

// EquipMain 把武器装备到主手。
func (c *DualWieldCadence) EquipMain(weapon WeaponSpec) error {
	return errNotImplemented
}

// EquipOffhand 把武器装备到副手。
func (c *DualWieldCadence) EquipOffhand(weapon WeaponSpec) error {
	return errNotImplemented
}

// UnequipMain 卸下主手，副手自动转为主手并重置交替序。
func (c *DualWieldCadence) UnequipMain() (DualWieldState, error) {
	return DualWieldState{}, errNotImplemented
}

// SubmitFrame 结算同一帧内提交的全部攻击输入。
func (c *DualWieldCadence) SubmitFrame(inputs []AttackInput) FrameResult {
	return FrameResult{}
}

// ForceSwitch 强制换手，收招期间换手会附加硬直。
func (c *DualWieldCadence) ForceSwitch() (DualWieldState, error) {
	return DualWieldState{}, errNotImplemented
}

// Advance 按帧递减两只手的收招剩余帧与硬直剩余帧。
func (c *DualWieldCadence) Advance(ticks int) DualWieldState {
	return DualWieldState{}
}

// State 返回当前状态副本。
func (c *DualWieldCadence) State() DualWieldState {
	return DualWieldState{}
}

// Snapshot 输出包含当前手、收招剩余帧与交替序的绝对快照。
func (c *DualWieldCadence) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore 用快照整体替换状态。
func (c *DualWieldCadence) Restore(data []byte) error {
	return errNotImplemented
}

// Stats 返回双持统计副本。
func (c *DualWieldCadence) Stats() DualWieldStats {
	return DualWieldStats{}
}
