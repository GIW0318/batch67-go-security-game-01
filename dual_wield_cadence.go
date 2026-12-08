package task

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"math/big"
	"sort"
	"strings"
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
	if err := validateConfig(cfg); err != nil {
		return nil, err
	}
	return &DualWieldCadence{
		cfg:         cfg,
		currentHand: HandMain,
	}, nil
}

// Config 返回当前配置副本。
func (c *DualWieldCadence) Config() DualWieldConfig {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.cfg
}

// EquipMain 把武器装备到主手。
func (c *DualWieldCadence) EquipMain(weapon WeaponSpec) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.mainWeapon.ID != "" {
		return ErrHandOccupied
	}
	weapon = canonicalWeapon(weapon)
	if weapon.ID == "" || (c.offhandWeapon.ID != "" && weapon.ID == c.offhandWeapon.ID) {
		return ErrInvalidWeapon
	}
	c.mainWeapon = weapon
	return nil
}

// EquipOffhand 把武器装备到副手。
func (c *DualWieldCadence) EquipOffhand(weapon WeaponSpec) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.offhandWeapon.ID != "" {
		return ErrHandOccupied
	}
	weapon = canonicalWeapon(weapon)
	if weapon.ID == "" || (c.mainWeapon.ID != "" && weapon.ID == c.mainWeapon.ID) {
		return ErrInvalidWeapon
	}
	c.offhandWeapon = weapon

	// 若主手已经出手且仍在收招，补装副手也应把下一手的切换排入队中。
	if c.currentHand == HandMain && c.mainRecovery > 0 && c.alternation > 0 {
		c.pendingSwitch = true
	}
	return nil
}

// UnequipMain 卸下主手，副手自动转为主手并重置交替序。
func (c *DualWieldCadence) UnequipMain() (DualWieldState, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.mainWeapon.ID == "" {
		return DualWieldState{}, ErrNoWeapon
	}

	if c.offhandWeapon.ID != "" {
		c.mainWeapon = c.offhandWeapon
		c.mainRecovery = c.offhandRecovery
		c.offhandWeapon = WeaponSpec{}
		c.offhandRecovery = 0
	} else {
		c.mainWeapon = WeaponSpec{}
		c.mainRecovery = 0
	}
	c.currentHand = HandMain
	c.alternation = 0
	c.pendingSwitch = false
	return c.stateLocked(), nil
}

// SubmitFrame 结算同一帧内提交的全部攻击输入。
func (c *DualWieldCadence) SubmitFrame(inputs []AttackInput) FrameResult {
	c.mu.Lock()
	defer c.mu.Unlock()

	result := FrameResult{Outcomes: make([]AttackOutcome, len(inputs))}
	if len(inputs) == 0 {
		return result
	}

	order := make([]int, len(inputs))
	for i := range order {
		order[i] = i
		result.Outcomes[i] = AttackOutcome{Seq: inputs[i].Seq, Hand: inputs[i].Hand}
	}
	sort.SliceStable(order, func(i, j int) bool {
		return inputs[order[i]].Seq < inputs[order[j]].Seq
	})

	blockReason := c.currentAttackBlockedLocked()
	selected := -1
	for _, index := range order {
		input := inputs[index]
		outcome := &result.Outcomes[index]

		if input.Seq <= 0 {
			outcome.Reason = "invalid_seq"
			continue
		}
		if !validHand(input.Hand) {
			outcome.Reason = "invalid_hand"
			continue
		}
		if input.Hand != c.currentHand {
			outcome.Reason = "wrong_hand"
			continue
		}
		if blockReason != "" {
			outcome.Reason = blockReason
			continue
		}
		if selected < 0 {
			selected = index
			continue
		}
		if input.Seq == inputs[selected].Seq {
			outcome.Reason = "duplicate"
		} else {
			outcome.Reason = "superseded"
		}
	}

	if selected >= 0 {
		c.settleAttackLocked(inputs[selected], &result.Outcomes[selected])
		result.Accepted = 1
		result.StaminaSpent = c.cfg.StaminaPerAttack
	}
	result.Rejected = len(inputs) - result.Accepted
	c.stats.Rejected = saturatingAdd(c.stats.Rejected, result.Rejected)

	// 输出按攻击序号稳定排列；相同序号保持提交顺序。
	sort.SliceStable(result.Outcomes, func(i, j int) bool {
		return result.Outcomes[i].Seq < result.Outcomes[j].Seq
	})
	return result
}

// ForceSwitch 强制换手，收招期间换手会附加硬直。
func (c *DualWieldCadence) ForceSwitch() (DualWieldState, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.stagger > 0 {
		return c.stateLocked(), ErrStaggered
	}
	if c.mainWeapon.ID == "" {
		return c.stateLocked(), ErrNoWeapon
	}

	next := HandOffhand
	if c.currentHand == HandOffhand {
		next = HandMain
	}
	if next == HandOffhand && c.offhandWeapon.ID == "" {
		return c.stateLocked(), ErrNoWeapon
	}

	if c.mainRecovery > 0 || c.offhandRecovery > 0 {
		c.stagger = addClamp(c.stagger, c.cfg.StaggerFrames, c.cfg.MaxStaggerFrames)
	}
	c.currentHand = next
	c.pendingSwitch = false
	return c.stateLocked(), nil
}

// Advance 按帧递减两只手的收招剩余帧与硬直剩余帧。
func (c *DualWieldCadence) Advance(ticks int) DualWieldState {
	c.mu.Lock()
	defer c.mu.Unlock()

	if ticks <= 0 {
		return c.stateLocked()
	}

	if c.stagger > 0 {
		consumed := c.stagger
		if ticks < consumed {
			consumed = ticks
		}
		c.stats.StaggerTicks = saturatingAdd(c.stats.StaggerTicks, consumed)
		c.stagger = subtractFloor(c.stagger, ticks)
	}
	c.mainRecovery = subtractFloor(c.mainRecovery, ticks)
	c.offhandRecovery = subtractFloor(c.offhandRecovery, ticks)

	if c.pendingSwitch && c.currentRecoveryLocked() == 0 {
		next := HandOffhand
		if c.currentHand == HandOffhand {
			next = HandMain
		}
		if c.weaponForHandLocked(next) != "" {
			c.currentHand = next
		}
		c.pendingSwitch = false
	}
	return c.stateLocked()
}

// State 返回当前状态副本。
func (c *DualWieldCadence) State() DualWieldState {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.stateLocked()
}

// Snapshot 输出包含当前手、收招剩余帧与交替序的绝对快照。
func (c *DualWieldCadence) Snapshot() ([]byte, error) {
	c.mu.Lock()
	snapshot := dualWieldSnapshot{
		Version:         dualWieldSnapshotVersion,
		Config:          c.cfg,
		MainWeapon:      c.mainWeapon,
		OffhandWeapon:   c.offhandWeapon,
		CurrentHand:     c.currentHand,
		MainRecovery:    c.mainRecovery,
		OffhandRecovery: c.offhandRecovery,
		Stagger:         c.stagger,
		Alternation:     c.alternation,
		PendingSwitch:   c.pendingSwitch,
		Stats:           c.stats,
	}
	c.mu.Unlock()
	return json.Marshal(snapshot)
}

// Restore 用快照整体替换状态。
func (c *DualWieldCadence) Restore(data []byte) error {
	if len(bytes.TrimSpace(data)) == 0 {
		return ErrBadSnapshot
	}

	var snapshot dualWieldSnapshot
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&snapshot); err != nil {
		return ErrBadSnapshot
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		return ErrBadSnapshot
	}

	state, err := validateSnapshot(snapshot)
	if err != nil {
		return ErrBadSnapshot
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	c.cfg = state.cfg
	c.mainWeapon = state.mainWeapon
	c.offhandWeapon = state.offhandWeapon
	c.currentHand = state.currentHand
	c.mainRecovery = state.mainRecovery
	c.offhandRecovery = state.offhandRecovery
	c.stagger = state.stagger
	c.alternation = state.alternation
	c.pendingSwitch = state.pendingSwitch
	c.stats = state.stats
	if c.currentHand == "" {
		c.currentHand = HandMain
	}
	return nil
}

// Stats 返回双持统计副本。
func (c *DualWieldCadence) Stats() DualWieldStats {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.stats
}

const dualWieldSnapshotVersion = 1

type dualWieldSnapshot struct {
	Version         int             `json:"version"`
	Config          DualWieldConfig `json:"config"`
	MainWeapon      WeaponSpec      `json:"main_weapon"`
	OffhandWeapon   WeaponSpec      `json:"offhand_weapon"`
	CurrentHand     string          `json:"current_hand"`
	MainRecovery    int             `json:"main_recovery"`
	OffhandRecovery int             `json:"offhand_recovery"`
	Stagger         int             `json:"stagger"`
	Alternation     int             `json:"alternation"`
	PendingSwitch   bool            `json:"pending_switch"`
	Stats           DualWieldStats  `json:"stats"`
}

type restoredDualWieldState struct {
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

func validateConfig(cfg DualWieldConfig) error {
	maxInt := int(^uint(0) >> 1)
	if cfg.MainDamage <= 0 ||
		cfg.OffhandPercent < 10 ||
		cfg.OffhandPercent > 100 ||
		cfg.WindupFrames <= 0 ||
		cfg.RecoveryFrames < 0 ||
		cfg.StaggerFrames < 0 ||
		cfg.MaxStaggerFrames < cfg.StaggerFrames ||
		cfg.StaminaPerAttack <= 0 ||
		cfg.WindupFrames > maxInt-cfg.RecoveryFrames {
		return ErrInvalidConfig
	}
	return nil
}

func canonicalWeapon(weapon WeaponSpec) WeaponSpec {
	weapon.ID = strings.TrimSpace(weapon.ID)
	weapon.Exclusive = strings.TrimSpace(weapon.Exclusive)
	return weapon
}

func validHand(hand string) bool {
	return hand == HandMain || hand == HandOffhand
}

func (c *DualWieldCadence) currentAttackBlockedLocked() string {
	if c.stagger > 0 {
		return "stagger"
	}
	switch c.currentHand {
	case HandMain:
		if c.mainWeapon.ID == "" {
			return "no_weapon"
		}
		if c.mainRecovery > 0 {
			return "recovering"
		}
	case HandOffhand:
		if c.offhandWeapon.ID == "" {
			return "no_weapon"
		}
		if c.offhandRecovery > 0 {
			return "recovering"
		}
	default:
		return "invalid_hand"
	}
	return ""
}

func (c *DualWieldCadence) settleAttackLocked(input AttackInput, outcome *AttackOutcome) {
	hand := input.Hand
	weapon := c.mainWeapon
	if hand == HandOffhand {
		weapon = c.offhandWeapon
	}

	effects := make([]string, 0, 2)
	if weapon.Exclusive != "" {
		effects = append(effects, weapon.Exclusive)
	}
	if generic := strings.TrimSpace(input.GenericEffect); generic != "" {
		duplicate := false
		for _, effect := range effects {
			if effect == generic {
				duplicate = true
				break
			}
		}
		if !duplicate {
			effects = append(effects, generic)
		}
	}

	damage := c.cfg.MainDamage
	if hand == HandOffhand {
		damage = scalePercent(c.cfg.MainDamage, c.cfg.OffhandPercent)
	}

	recovery := c.cfg.WindupFrames + c.cfg.RecoveryFrames
	if hand == HandMain {
		c.mainRecovery = recovery
	} else {
		c.offhandRecovery = recovery
	}
	c.alternation = saturatingAdd(c.alternation, 1)
	c.pendingSwitch = c.otherHandHasWeaponLocked()
	c.stats.Attacks = saturatingAdd(c.stats.Attacks, 1)
	if hand == HandOffhand {
		c.stats.OffhandAttacks = saturatingAdd(c.stats.OffhandAttacks, 1)
	}

	*outcome = AttackOutcome{
		Seq:      input.Seq,
		Hand:     hand,
		Accepted: true,
		Damage:   damage,
		Stamina:  c.cfg.StaminaPerAttack,
		Effects:  effects,
	}
}

func (c *DualWieldCadence) otherHandHasWeaponLocked() bool {
	if c.currentHand == HandMain {
		return c.offhandWeapon.ID != ""
	}
	return c.mainWeapon.ID != ""
}

func (c *DualWieldCadence) currentRecoveryLocked() int {
	if c.currentHand == HandOffhand {
		return c.offhandRecovery
	}
	return c.mainRecovery
}

func (c *DualWieldCadence) weaponForHandLocked(hand string) string {
	if hand == HandOffhand {
		return c.offhandWeapon.ID
	}
	return c.mainWeapon.ID
}

func (c *DualWieldCadence) stateLocked() DualWieldState {
	currentHand := c.currentHand
	if currentHand == "" {
		currentHand = HandMain
	}
	return DualWieldState{
		MainWeapon:      c.mainWeapon.ID,
		OffhandWeapon:   c.offhandWeapon.ID,
		CurrentHand:     currentHand,
		MainRecovery:    c.mainRecovery,
		OffhandRecovery: c.offhandRecovery,
		Stagger:         c.stagger,
		Alternation:     c.alternation,
		PendingSwitch:   c.pendingSwitch,
	}
}

func validateSnapshot(snapshot dualWieldSnapshot) (restoredDualWieldState, error) {
	if snapshot.Version != dualWieldSnapshotVersion || validateConfig(snapshot.Config) != nil {
		return restoredDualWieldState{}, ErrBadSnapshot
	}

	mainWeapon := canonicalWeapon(snapshot.MainWeapon)
	offhandWeapon := canonicalWeapon(snapshot.OffhandWeapon)
	if mainWeapon.ID != "" && offhandWeapon.ID != "" && mainWeapon.ID == offhandWeapon.ID {
		return restoredDualWieldState{}, ErrBadSnapshot
	}
	if snapshot.CurrentHand != HandMain && snapshot.CurrentHand != HandOffhand {
		return restoredDualWieldState{}, ErrBadSnapshot
	}
	if snapshot.CurrentHand == HandOffhand && offhandWeapon.ID == "" {
		return restoredDualWieldState{}, ErrBadSnapshot
	}

	total := snapshot.Config.WindupFrames + snapshot.Config.RecoveryFrames
	if snapshot.MainRecovery < 0 || snapshot.MainRecovery > total ||
		snapshot.OffhandRecovery < 0 || snapshot.OffhandRecovery > total ||
		snapshot.Stagger < 0 || snapshot.Stagger > snapshot.Config.MaxStaggerFrames ||
		snapshot.Alternation < 0 ||
		snapshot.Stats.Attacks < 0 ||
		snapshot.Stats.OffhandAttacks < 0 ||
		snapshot.Stats.OffhandAttacks > snapshot.Stats.Attacks ||
		snapshot.Stats.StaggerTicks < 0 ||
		snapshot.Stats.Rejected < 0 {
		return restoredDualWieldState{}, ErrBadSnapshot
	}
	if snapshot.PendingSwitch && snapshot.Alternation == 0 {
		return restoredDualWieldState{}, ErrBadSnapshot
	}
	if snapshot.PendingSwitch {
		otherReady := false
		if snapshot.CurrentHand == HandMain {
			otherReady = offhandWeapon.ID != ""
		} else {
			otherReady = mainWeapon.ID != ""
		}
		if !otherReady {
			return restoredDualWieldState{}, ErrBadSnapshot
		}
	}

	cfg := snapshot.Config
	return restoredDualWieldState{
		cfg:             cfg,
		mainWeapon:      mainWeapon,
		offhandWeapon:   offhandWeapon,
		currentHand:     snapshot.CurrentHand,
		mainRecovery:    snapshot.MainRecovery,
		offhandRecovery: snapshot.OffhandRecovery,
		stagger:         snapshot.Stagger,
		alternation:     snapshot.Alternation,
		pendingSwitch:   snapshot.PendingSwitch,
		stats:           snapshot.Stats,
	}, nil
}

func scalePercent(value, percent int) int {
	if value <= 0 || percent <= 0 {
		return 0
	}
	if percent == 100 {
		return value
	}
	if value <= int(^uint(0)>>1)/percent {
		return value * percent / 100
	}
	product := new(big.Int).Mul(big.NewInt(int64(value)), big.NewInt(int64(percent)))
	scaled := new(big.Int).Div(product, big.NewInt(100))
	if scaled.IsInt64() {
		return int(scaled.Int64())
	}
	return int(^uint(0) >> 1)
}

func subtractFloor(value, ticks int) int {
	if value <= 0 {
		return 0
	}
	if ticks >= value {
		return 0
	}
	return value - ticks
}

func addClamp(value, add, maximum int) int {
	if add <= 0 {
		return value
	}
	if value >= maximum {
		return maximum
	}
	if add > maximum-value {
		return maximum
	}
	return value + add
}

func saturatingAdd(value, add int) int {
	if add <= 0 {
		return value
	}
	maxInt := int(^uint(0) >> 1)
	if value > maxInt-add {
		return maxInt
	}
	return value + add
}
