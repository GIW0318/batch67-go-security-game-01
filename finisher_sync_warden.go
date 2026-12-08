package task

import (
	"errors"
	"sync"
)

var (
	errNotImplemented = errors.New("finisher_sync_warden: not implemented")

	// ErrInvalidConfig 表示终结技配置不满足约束。
	ErrInvalidConfig = errors.New("finisher_sync_warden: invalid config")
	// ErrNotFinishable 表示目标不满足终结条件。
	ErrNotFinishable = errors.New("finisher_sync_warden: target not finishable")
	// ErrAttackerCooling 表示发起者仍处于终结技冷却。
	ErrAttackerCooling = errors.New("finisher_sync_warden: attacker cooling")
	// ErrCombatantLocked 表示发起者或目标已被其他会话锁定。
	ErrCombatantLocked = errors.New("finisher_sync_warden: combatant locked")
	// ErrSessionBudget 表示同时进行的会话数超过上限。
	ErrSessionBudget = errors.New("finisher_sync_warden: session budget exceeded")
	// ErrSessionClosed 表示会话已经完成或中断。
	ErrSessionClosed = errors.New("finisher_sync_warden: session closed")
	// ErrUnknownSession 表示会话编号不存在。
	ErrUnknownSession = errors.New("finisher_sync_warden: unknown session")
	// ErrBadSnapshot 表示快照为空或无法解析。
	ErrBadSnapshot = errors.New("finisher_sync_warden: bad snapshot")
)

// FinisherConfig 描述终结阈值、打断预算与冷却参数。
type FinisherConfig struct {
	ThresholdPercent int `json:"threshold_percent"`
	InterruptBudget  int `json:"interrupt_budget"`
	MaxFrames        int `json:"max_frames"`
	CooldownFrames   int `json:"cooldown_frames"`
	MaxSessions      int `json:"max_sessions"`
}

// FinisherRequest 是一次终结技发起请求。
type FinisherRequest struct {
	SessionID   string `json:"session_id"`
	AttackerID  string `json:"attacker_id"`
	TargetID    string `json:"target_id"`
	TargetHP    int    `json:"target_hp"`
	TargetMaxHP int    `json:"target_max_hp"`
	TargetState string `json:"target_state"`
}

// FinisherSession 是终结技会话的绝对状态。
type FinisherSession struct {
	ID                 string `json:"id"`
	Generation         uint64 `json:"generation"`
	AttackerID         string `json:"attacker_id"`
	TargetID           string `json:"target_id"`
	State              string `json:"state"`
	BudgetRemaining    int    `json:"budget_remaining"`
	BudgetUsed         int    `json:"budget_used"`
	ElapsedFrames      int    `json:"elapsed_frames"`
	TargetHPAtStart    int    `json:"target_hp_at_start"`
	TargetStateAtStart string `json:"target_state_at_start"`
	Kill               bool   `json:"kill"`
	LootOwner          string `json:"loot_owner"`
	Cooldown           int    `json:"cooldown"`
}

// FinisherResult 是终结技完成的结算结果。
type FinisherResult struct {
	SessionID string `json:"session_id"`
	Completed bool   `json:"completed"`
	Kill      bool   `json:"kill"`
	LootOwner string `json:"loot_owner"`
	Cooldown  int    `json:"cooldown"`
	Reason    string `json:"reason"`
}

// FinisherEvent 是逐帧推进产生的事件。
type FinisherEvent struct {
	SessionID string `json:"session_id"`
	Kind      string `json:"kind"`
	Frame     int    `json:"frame"`
	Detail    string `json:"detail"`
}

// FinisherStats 汇总发起、完成、中断与外部伤害统计。
type FinisherStats struct {
	Begins         int `json:"begins"`
	Reused         int `json:"reused"`
	Completed      int `json:"completed"`
	Interrupted    int `json:"interrupted"`
	ExternalDamage int `json:"external_damage"`
	Kills          int `json:"kills"`
}

// FinisherSyncWarden 维护终结技会话、动画代际、双方锁定与打断预算。
type FinisherSyncWarden struct {
	mu         sync.Mutex
	cfg        FinisherConfig
	generation uint64
	order      []string
	sessions   map[string]*FinisherSession
	locked     map[string]string
	cooldowns  map[string]int
	stats      FinisherStats
}

// NewFinisherSyncWarden 校验配置并创建终结技同步账。
func NewFinisherSyncWarden(cfg FinisherConfig) (*FinisherSyncWarden, error) {
	return nil, errNotImplemented
}

// Config 返回当前配置副本。
func (w *FinisherSyncWarden) Config() FinisherConfig {
	return FinisherConfig{}
}

// Begin 发起终结技；同一目标已有会话时返回既有会话。
func (w *FinisherSyncWarden) Begin(req FinisherRequest) (FinisherSession, bool, error) {
	return FinisherSession{}, false, errNotImplemented
}

// ExternalDamage 把外部伤害累计进打断预算。
func (w *FinisherSyncWarden) ExternalDamage(sessionID string, damage int) (FinisherSession, error) {
	return FinisherSession{}, errNotImplemented
}

// ControlInitiator 在锁定期间控制发起者并中断会话。
func (w *FinisherSyncWarden) ControlInitiator(sessionID string) (FinisherSession, error) {
	return FinisherSession{}, errNotImplemented
}

// Advance 按帧推进会话并递减冷却。
func (w *FinisherSyncWarden) Advance(frames int) []FinisherEvent {
	return nil
}

// Complete 完成仍处于锁定状态的终结技会话。
func (w *FinisherSyncWarden) Complete(sessionID string) (FinisherResult, error) {
	return FinisherResult{}, errNotImplemented
}

// Session 查询会话状态副本。
func (w *FinisherSyncWarden) Session(id string) (FinisherSession, bool) {
	return FinisherSession{}, false
}

// Cooldown 返回发起者的终结技冷却剩余帧。
func (w *FinisherSyncWarden) Cooldown(attackerID string) int {
	return 0
}

// Stats 返回终结技统计副本。
func (w *FinisherSyncWarden) Stats() FinisherStats {
	return FinisherStats{}
}

// Snapshot 输出包含代际、锁定与打断预算的绝对快照。
func (w *FinisherSyncWarden) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore 用快照整体替换状态。
func (w *FinisherSyncWarden) Restore(data []byte) error {
	return errNotImplemented
}
