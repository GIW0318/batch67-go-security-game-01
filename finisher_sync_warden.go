package task

import (
	"encoding/json"
	"errors"
	"math/bits"
	"sort"
	"sync"
)

var (
	// ErrInvalidConfig 表示终结技配置不满足约束。
	ErrInvalidConfig = errors.New("finisher_sync_warden: invalid config")
	// ErrInvalidRequest 表示终结技请求缺少必要字段或字段不合法。
	ErrInvalidRequest = errors.New("finisher_sync_warden: invalid request")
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
	// ErrInvalidDamage 表示伤害值或其累计结果不合法。
	ErrInvalidDamage = errors.New("finisher_sync_warden: invalid damage")
	// ErrBadSnapshot 表示快照为空或无法解析。
	ErrBadSnapshot = errors.New("finisher_sync_warden: bad snapshot")
)

const (
	stateLocked      = "locked"
	stateInterrupted = "interrupted"
	stateCompleted   = "completed"

	snapshotVersion = 1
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

type finisherSnapshot struct {
	Version    int               `json:"version"`
	Generation uint64            `json:"generation"`
	Config     FinisherConfig    `json:"config"`
	Order      []string          `json:"order"`
	Sessions   []FinisherSession `json:"sessions"`
	Locked     map[string]string `json:"locked"`
	Cooldowns  map[string]int    `json:"cooldowns"`
	Stats      FinisherStats     `json:"stats"`
}

// NewFinisherSyncWarden 校验配置并创建终结技同步账。
func NewFinisherSyncWarden(cfg FinisherConfig) (*FinisherSyncWarden, error) {
	if err := validateConfig(cfg); err != nil {
		return nil, err
	}
	return &FinisherSyncWarden{
		cfg:       cfg,
		sessions:  make(map[string]*FinisherSession),
		locked:    make(map[string]string),
		cooldowns: make(map[string]int),
	}, nil
}

// Config 返回当前配置副本。
func (w *FinisherSyncWarden) Config() FinisherConfig {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.cfg
}

// Begin 发起终结技；同一目标已有会话时返回既有会话。
func (w *FinisherSyncWarden) Begin(req FinisherRequest) (FinisherSession, bool, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	if req.SessionID == "" || req.AttackerID == "" || req.TargetID == "" {
		return FinisherSession{}, false, ErrInvalidRequest
	}

	if session, ok := w.sessions[req.SessionID]; ok {
		w.stats.Reused++
		return *session, true, nil
	}
	if session := w.activeSessionForTargetLocked(req.TargetID); session != nil {
		w.stats.Reused++
		return *session, true, nil
	}

	if req.TargetMaxHP <= 0 || req.TargetHP < 0 || req.TargetHP > req.TargetMaxHP ||
		req.TargetState != "finishable" || !belowThreshold(req.TargetHP, req.TargetMaxHP, w.cfg.ThresholdPercent) {
		return FinisherSession{}, false, ErrNotFinishable
	}
	if req.AttackerID == req.TargetID {
		return FinisherSession{}, false, ErrCombatantLocked
	}
	if w.cooldowns[req.AttackerID] > 0 {
		return FinisherSession{}, false, ErrAttackerCooling
	}
	if _, ok := w.locked[req.AttackerID]; ok {
		return FinisherSession{}, false, ErrCombatantLocked
	}
	if _, ok := w.locked[req.TargetID]; ok {
		return FinisherSession{}, false, ErrCombatantLocked
	}
	if w.activeCountLocked() >= w.cfg.MaxSessions {
		return FinisherSession{}, false, ErrSessionBudget
	}

	w.generation++
	session := &FinisherSession{
		ID:                 req.SessionID,
		Generation:         w.generation,
		AttackerID:         req.AttackerID,
		TargetID:           req.TargetID,
		State:              stateLocked,
		BudgetRemaining:    w.cfg.InterruptBudget,
		BudgetUsed:         0,
		ElapsedFrames:      0,
		TargetHPAtStart:    req.TargetHP,
		TargetStateAtStart: req.TargetState,
	}
	w.sessions[session.ID] = session
	w.order = append(w.order, session.ID)
	w.locked[session.AttackerID] = session.ID
	w.locked[session.TargetID] = session.ID
	w.stats.Begins++
	return *session, false, nil
}

// ExternalDamage 把外部伤害累计进打断预算。
func (w *FinisherSyncWarden) ExternalDamage(sessionID string, damage int) (FinisherSession, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	session, ok := w.sessions[sessionID]
	if !ok {
		return FinisherSession{}, ErrUnknownSession
	}
	if session.State != stateLocked {
		return *session, ErrSessionClosed
	}
	if damage < 0 {
		return *session, ErrInvalidDamage
	}
	if damage == 0 {
		return *session, nil
	}
	if damage > maxInt-session.BudgetUsed || damage > maxInt-w.stats.ExternalDamage {
		return *session, ErrInvalidDamage
	}

	// The full damage is recorded before checking the threshold. The check and
	// the state transition happen in this same locked critical section, so an
	// over-budget hit interrupts with zero-frame delay without losing precision.
	session.BudgetUsed += damage
	session.BudgetRemaining = w.cfg.InterruptBudget - session.BudgetUsed
	w.stats.ExternalDamage += damage
	if session.BudgetUsed > w.cfg.InterruptBudget {
		w.interruptLocked(session)
	}
	return *session, nil
}

// ControlInitiator 在锁定期间控制发起者并中断会话。
func (w *FinisherSyncWarden) ControlInitiator(sessionID string) (FinisherSession, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	session, ok := w.sessions[sessionID]
	if !ok {
		return FinisherSession{}, ErrUnknownSession
	}
	if session.State != stateLocked {
		return *session, ErrSessionClosed
	}
	w.interruptLocked(session)
	return *session, nil
}

// Advance 按帧推进会话并递减冷却。
func (w *FinisherSyncWarden) Advance(frames int) []FinisherEvent {
	if frames <= 0 {
		return nil
	}

	w.mu.Lock()
	defer w.mu.Unlock()

	events := make([]FinisherEvent, 0)
	for _, sessionID := range w.order {
		session, ok := w.sessions[sessionID]
		if !ok || session.State != stateLocked {
			continue
		}
		remaining := w.cfg.MaxFrames - session.ElapsedFrames
		if remaining <= 0 {
			session.ElapsedFrames = w.cfg.MaxFrames
			w.interruptLocked(session)
			events = append(events, FinisherEvent{
				SessionID: session.ID,
				Kind:      stateInterrupted,
				Frame:     session.ElapsedFrames,
				Detail:    "max_frames",
			})
			continue
		}
		if frames >= remaining {
			session.ElapsedFrames = w.cfg.MaxFrames
			w.interruptLocked(session)
			events = append(events, FinisherEvent{
				SessionID: session.ID,
				Kind:      stateInterrupted,
				Frame:     session.ElapsedFrames,
				Detail:    "max_frames",
			})
			continue
		}
		session.ElapsedFrames += frames
	}

	sort.SliceStable(events, func(i, j int) bool {
		return events[i].Frame < events[j].Frame
	})

	for attackerID, cooldown := range w.cooldowns {
		if frames >= cooldown {
			delete(w.cooldowns, attackerID)
			continue
		}
		w.cooldowns[attackerID] = cooldown - frames
	}
	return events
}

// Complete 完成仍处于锁定状态的终结技会话。
func (w *FinisherSyncWarden) Complete(sessionID string) (FinisherResult, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	session, ok := w.sessions[sessionID]
	if !ok {
		return FinisherResult{}, ErrUnknownSession
	}
	if session.State != stateLocked {
		return FinisherResult{}, ErrSessionClosed
	}

	session.State = stateCompleted
	session.Kill = true
	session.LootOwner = session.AttackerID
	session.Cooldown = w.cfg.CooldownFrames
	w.unlockLocked(session)
	w.stats.Completed++
	w.stats.Kills++
	if w.cfg.CooldownFrames > 0 {
		w.cooldowns[session.AttackerID] = w.cfg.CooldownFrames
	} else {
		delete(w.cooldowns, session.AttackerID)
	}

	return FinisherResult{
		SessionID: session.ID,
		Completed: true,
		Kill:      true,
		LootOwner: session.AttackerID,
		Cooldown:  w.cfg.CooldownFrames,
		Reason:    "kill",
	}, nil
}

// Session 查询会话状态副本。
func (w *FinisherSyncWarden) Session(id string) (FinisherSession, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()

	session, ok := w.sessions[id]
	if !ok {
		return FinisherSession{}, false
	}
	return *session, true
}

// Cooldown 返回发起者的终结技冷却剩余帧。
func (w *FinisherSyncWarden) Cooldown(attackerID string) int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.cooldowns[attackerID]
}

// Stats 返回终结技统计副本。
func (w *FinisherSyncWarden) Stats() FinisherStats {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.stats
}

// Snapshot 输出包含代际、锁定与打断预算的绝对快照。
func (w *FinisherSyncWarden) Snapshot() ([]byte, error) {
	w.mu.Lock()
	state := finisherSnapshot{
		Version:    snapshotVersion,
		Generation: w.generation,
		Config:     w.cfg,
		Order:      append([]string{}, w.order...),
		Sessions:   make([]FinisherSession, 0, len(w.order)),
		Locked:     make(map[string]string, len(w.locked)),
		Cooldowns:  make(map[string]int, len(w.cooldowns)),
		Stats:      w.stats,
	}
	for _, sessionID := range w.order {
		if session, ok := w.sessions[sessionID]; ok {
			state.Sessions = append(state.Sessions, *session)
		}
	}
	for combatantID, sessionID := range w.locked {
		state.Locked[combatantID] = sessionID
	}
	for attackerID, cooldown := range w.cooldowns {
		state.Cooldowns[attackerID] = cooldown
	}
	w.mu.Unlock()

	return json.Marshal(state)
}

// Restore 用快照整体替换状态。
func (w *FinisherSyncWarden) Restore(data []byte) error {
	if len(data) == 0 {
		return ErrBadSnapshot
	}
	var state finisherSnapshot
	if err := json.Unmarshal(data, &state); err != nil {
		return ErrBadSnapshot
	}

	w.mu.Lock()
	cfg := w.cfg
	w.mu.Unlock()
	if !validSnapshot(&state, cfg) {
		return ErrBadSnapshot
	}

	sessions := make(map[string]*FinisherSession, len(state.Sessions))
	for i := range state.Sessions {
		session := state.Sessions[i]
		copySession := session
		sessions[session.ID] = &copySession
	}
	locked := make(map[string]string, len(state.Locked))
	for combatantID, sessionID := range state.Locked {
		locked[combatantID] = sessionID
	}
	cooldowns := make(map[string]int, len(state.Cooldowns))
	for attackerID, cooldown := range state.Cooldowns {
		cooldowns[attackerID] = cooldown
	}

	w.mu.Lock()
	defer w.mu.Unlock()
	w.generation = state.Generation
	w.order = append([]string{}, state.Order...)
	w.sessions = sessions
	w.locked = locked
	w.cooldowns = cooldowns
	w.stats = state.Stats
	return nil
}

func validateConfig(cfg FinisherConfig) error {
	if cfg.ThresholdPercent <= 0 || cfg.ThresholdPercent > 100 ||
		cfg.InterruptBudget <= 0 || cfg.MaxFrames <= 0 ||
		cfg.CooldownFrames < 0 || cfg.MaxSessions <= 0 {
		return ErrInvalidConfig
	}
	return nil
}

func belowThreshold(hp, maxHP, thresholdPercent int) bool {
	if hp < 0 || maxHP <= 0 || hp > maxHP {
		return false
	}
	hpHigh, hpLow := bits.Mul64(uint64(hp), 100)
	maxHigh, maxLow := bits.Mul64(uint64(maxHP), uint64(thresholdPercent))
	return hpHigh < maxHigh || (hpHigh == maxHigh && hpLow < maxLow)
}

func (w *FinisherSyncWarden) activeSessionForTargetLocked(targetID string) *FinisherSession {
	sessionID, ok := w.locked[targetID]
	if !ok {
		return nil
	}
	session, ok := w.sessions[sessionID]
	if !ok || session.State != stateLocked {
		return nil
	}
	return session
}

func (w *FinisherSyncWarden) activeCountLocked() int {
	// A locked session always owns exactly two distinct combatant entries.
	return len(w.locked) / 2
}

func (w *FinisherSyncWarden) interruptLocked(session *FinisherSession) {
	session.State = stateInterrupted
	session.Kill = false
	session.LootOwner = ""
	w.unlockLocked(session)
	w.stats.Interrupted++
}

func (w *FinisherSyncWarden) unlockLocked(session *FinisherSession) {
	if sessionID, ok := w.locked[session.AttackerID]; ok && sessionID == session.ID {
		delete(w.locked, session.AttackerID)
	}
	if sessionID, ok := w.locked[session.TargetID]; ok && sessionID == session.ID {
		delete(w.locked, session.TargetID)
	}
}

func validSnapshot(state *finisherSnapshot, cfg FinisherConfig) bool {
	if state == nil || state.Version != snapshotVersion || state.Config != cfg {
		return false
	}
	if state.Stats.Begins < 0 || state.Stats.Reused < 0 || state.Stats.Completed < 0 ||
		state.Stats.Interrupted < 0 || state.Stats.ExternalDamage < 0 || state.Stats.Kills < 0 {
		return false
	}
	if len(state.Order) != len(state.Sessions) {
		return false
	}

	sessionByID := make(map[string]FinisherSession, len(state.Sessions))
	expectedLocks := make(map[string]string, len(state.Sessions)*2)
	active := 0
	maxGeneration := uint64(0)
	usedTotal := 0
	completed := 0
	interrupted := 0
	for _, session := range state.Sessions {
		if session.ID == "" || session.AttackerID == "" || session.TargetID == "" ||
			session.AttackerID == session.TargetID || session.Generation == 0 ||
			session.BudgetUsed < 0 || session.ElapsedFrames < 0 ||
			session.ElapsedFrames > cfg.MaxFrames {
			return false
		}
		if _, exists := sessionByID[session.ID]; exists {
			return false
		}
		sessionByID[session.ID] = session
		if session.Generation > maxGeneration {
			maxGeneration = session.Generation
		}
		if session.BudgetRemaining != cfg.InterruptBudget-session.BudgetUsed {
			return false
		}
		if session.BudgetUsed > cfg.InterruptBudget && session.State != stateInterrupted {
			return false
		}
		if session.BudgetUsed > maxInt-usedTotal {
			return false
		}
		usedTotal += session.BudgetUsed

		switch session.State {
		case stateLocked:
			if active++; active > cfg.MaxSessions {
				return false
			}
			if session.Kill || session.LootOwner != "" {
				return false
			}
			if _, exists := expectedLocks[session.AttackerID]; exists {
				return false
			}
			if _, exists := expectedLocks[session.TargetID]; exists {
				return false
			}
			expectedLocks[session.AttackerID] = session.ID
			expectedLocks[session.TargetID] = session.ID
		case stateInterrupted:
			interrupted++
			if session.Kill || session.LootOwner != "" {
				return false
			}
		case stateCompleted:
			completed++
			if !session.Kill || session.LootOwner != session.AttackerID {
				return false
			}
		default:
			return false
		}
	}
	if state.Generation < maxGeneration || state.Generation == 0 && len(state.Sessions) > 0 {
		return false
	}

	orderedIDs := make(map[string]struct{}, len(state.Order))
	for _, sessionID := range state.Order {
		if _, ok := sessionByID[sessionID]; !ok {
			return false
		}
		if _, exists := orderedIDs[sessionID]; exists {
			return false
		}
		orderedIDs[sessionID] = struct{}{}
	}
	if len(state.Locked) != len(expectedLocks) {
		return false
	}
	for combatantID, sessionID := range state.Locked {
		if expectedLocks[combatantID] != sessionID {
			return false
		}
	}
	for attackerID, cooldown := range state.Cooldowns {
		if attackerID == "" || cooldown <= 0 {
			return false
		}
		if _, locked := expectedLocks[attackerID]; locked {
			return false
		}
	}
	if state.Stats.Begins != len(state.Sessions) || state.Stats.ExternalDamage != usedTotal ||
		state.Stats.Completed != completed || state.Stats.Interrupted != interrupted ||
		state.Stats.Kills != completed {
		return false
	}
	return true
}

const maxInt = int(^uint(0) >> 1)
