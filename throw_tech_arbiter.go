package task

import (
	"encoding/json"
	"errors"
	"fmt"
	"sync"
)

var (
	errNotImplemented = errors.New("throw_tech_arbiter: not implemented")

	// ErrInvalidConfig 表示投技配置不满足约束。
	ErrInvalidConfig = errors.New("throw_tech_arbiter: invalid config")
	// ErrDuplicateSession 表示会话编号已经存在。
	ErrDuplicateSession = errors.New("throw_tech_arbiter: duplicate session")
	// ErrTargetBusy 表示目标已有未结束的投技会话。
	ErrTargetBusy = errors.New("throw_tech_arbiter: target busy")
	// ErrAttackerCooling 表示攻击方仍处于投技冷却。
	ErrAttackerCooling = errors.New("throw_tech_arbiter: attacker cooling")
	// ErrUnknownSession 表示会话编号不存在。
	ErrUnknownSession = errors.New("throw_tech_arbiter: unknown session")
	// ErrNotGrabbed 表示会话尚未进入抓住状态。
	ErrNotGrabbed = errors.New("throw_tech_arbiter: not grabbed")
	// ErrEscapeWindowClosed 表示挣脱窗口已经关闭。
	ErrEscapeWindowClosed = errors.New("throw_tech_arbiter: escape window closed")
	// ErrNoEscapeCharge 表示目标已经没有挣脱次数。
	ErrNoEscapeCharge = errors.New("throw_tech_arbiter: no escape charge")
	// ErrWindowOpen 表示挣脱窗口仍然开启，不能结算投技。
	ErrWindowOpen = errors.New("throw_tech_arbiter: escape window open")
	// ErrNotResolvable 表示当前状态无法结算投技。
	ErrNotResolvable = errors.New("throw_tech_arbiter: not resolvable")
	// ErrBadSnapshot 表示快照为空或无法解析。
	ErrBadSnapshot = errors.New("throw_tech_arbiter: bad snapshot")
	// ErrInvalidRequest 表示投技请求缺少必要标识。
	ErrInvalidRequest = errors.New("throw_tech_arbiter: invalid request")
)

// ThrowConfig 描述投技起手、挣脱窗口、连投递减与冷却参数。
type ThrowConfig struct {
	WindupFrames         int `json:"windup_frames"`
	BaseEscapeWindow     int `json:"base_escape_window"`
	MaxEscapeWindow      int `json:"max_escape_window"`
	WindowGrowthPerCombo int `json:"window_growth_per_combo"`
	ThrowDamage          int `json:"throw_damage"`
	DamageStepPerCombo   int `json:"damage_step_per_combo"`
	MinThrowDamage       int `json:"min_throw_damage"`
	CooldownFrames       int `json:"cooldown_frames"`
	ComboWindowFrames    int `json:"combo_window_frames"`
	SeparationFrames     int `json:"separation_frames"`
	EscapeCharges        int `json:"escape_charges"`
}

// ThrowRequest 是一次投技发起请求。
type ThrowRequest struct {
	SessionID        string `json:"session_id"`
	AttackerID       string `json:"attacker_id"`
	TargetID         string `json:"target_id"`
	TargetGrabbable  bool   `json:"target_grabbable"`
	TargetSuperArmor bool   `json:"target_super_armor"`
}

// ThrowSession 是投技会话的绝对状态。
type ThrowSession struct {
	ID                    string `json:"id"`
	AttackerID            string `json:"attacker_id"`
	TargetID              string `json:"target_id"`
	State                 string `json:"state"`
	WindupRemaining       int    `json:"windup_remaining"`
	EscapeWindowRemaining int    `json:"escape_window_remaining"`
	SeparationRemaining   int    `json:"separation_remaining"`
	ComboCount            int    `json:"combo_count"`
	Damage                int    `json:"damage"`
	StartedTick           int    `json:"started_tick"`
	GrabbedTick           int    `json:"grabbed_tick"`

	targetGrabbable  bool
	targetSuperArmor bool
}

// ThrowEvent 是逐帧推进产生的事件。
type ThrowEvent struct {
	SessionID string `json:"session_id"`
	Kind      string `json:"kind"`
	Tick      int    `json:"tick"`
	Detail    string `json:"detail"`
}

// EscapeOutcome 是一次挣脱提交的结果。
type EscapeOutcome struct {
	SessionID        string `json:"session_id"`
	Escaped          bool   `json:"escaped"`
	ChargesRemaining int    `json:"charges_remaining"`
	Reason           string `json:"reason"`
}

// ThrowOutcome 是一次投技结算的结果。
type ThrowOutcome struct {
	SessionID  string `json:"session_id"`
	Resolved   bool   `json:"resolved"`
	Escaped    bool   `json:"escaped"`
	Damage     int    `json:"damage"`
	ComboCount int    `json:"combo_count"`
	Cooldown   int    `json:"cooldown"`
	Reason     string `json:"reason"`
}

// ThrowStats 汇总投技发起、抓取、挣脱与结算计数。
type ThrowStats struct {
	Begins   int `json:"begins"`
	Grabs    int `json:"grabs"`
	Escapes  int `json:"escapes"`
	Throws   int `json:"throws"`
	Immune   int `json:"immune"`
	Rejected int `json:"rejected"`
	Denied   int `json:"denied"`
}

// ThrowTechArbiter 维护投技会话、挣脱窗口与按目标独立的连投记录。
type ThrowTechArbiter struct {
	mu        sync.Mutex
	cfg       ThrowConfig
	tick      int
	order     []string
	sessions  map[string]*ThrowSession
	cooldowns map[string]int
	combos    map[string]comboRecord
	charges   map[string]int
	stats     ThrowStats
}

type comboRecord struct {
	count    int
	lastTick int
}

const (
	stateWindup     = "windup"
	stateGrabbed    = "grabbed"
	stateExpired    = "expired"
	stateSeparation = "separation"
	stateSeparated  = "separated"
	stateImmune     = "immune"
	stateRejected   = "rejected"
	stateResolved   = "resolved"
)

// NewThrowTechArbiter 校验配置并创建投技裁定账。
func NewThrowTechArbiter(cfg ThrowConfig) (*ThrowTechArbiter, error) {
	if err := validateConfig(cfg); err != nil {
		return nil, err
	}
	return &ThrowTechArbiter{
		cfg:       cfg,
		order:     make([]string, 0),
		sessions:  make(map[string]*ThrowSession),
		cooldowns: make(map[string]int),
		combos:    make(map[string]comboRecord),
		charges:   make(map[string]int),
	}, nil
}

// Config 返回当前配置副本。
func (a *ThrowTechArbiter) Config() ThrowConfig {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.cfg
}

// Begin 发起一次投技会话，进入起手状态。
func (a *ThrowTechArbiter) Begin(req ThrowRequest) (ThrowSession, error) {
	if req.SessionID == "" || req.AttackerID == "" || req.TargetID == "" {
		return ThrowSession{}, ErrInvalidRequest
	}

	a.mu.Lock()
	defer a.mu.Unlock()
	if _, exists := a.sessions[req.SessionID]; exists {
		a.stats.Denied++
		return ThrowSession{}, ErrDuplicateSession
	}
	if a.cooldowns[req.AttackerID] > 0 {
		a.stats.Denied++
		return ThrowSession{}, ErrAttackerCooling
	}
	if a.targetBusyLocked(req.TargetID) {
		a.stats.Denied++
		return ThrowSession{}, ErrTargetBusy
	}

	session := &ThrowSession{
		ID:               req.SessionID,
		AttackerID:       req.AttackerID,
		TargetID:         req.TargetID,
		State:            stateWindup,
		WindupRemaining:  a.cfg.WindupFrames,
		StartedTick:      a.tick,
		targetGrabbable:  req.TargetGrabbable,
		targetSuperArmor: req.TargetSuperArmor,
	}
	a.sessions[session.ID] = session
	a.order = append(a.order, session.ID)
	a.stats.Begins++
	return *session, nil
}

// Advance 按帧推进全部会话并返回事件。
func (a *ThrowTechArbiter) Advance(frames int) []ThrowEvent {
	if frames <= 0 {
		return nil
	}

	a.mu.Lock()
	defer a.mu.Unlock()
	return a.advanceLocked(frames)
}

func (a *ThrowTechArbiter) advanceLocked(frames int) []ThrowEvent {
	events := make([]ThrowEvent, 0, 4)
	remainingFrames := frames
	for remainingFrames > 0 {
		delta := a.nextTransitionDelayLocked(remainingFrames)
		if delta <= 0 || delta > remainingFrames {
			delta = remainingFrames
		}
		a.advanceCooldownsLocked(delta)
		a.tick = saturatingAdd(a.tick, delta)
		remainingFrames -= delta
		a.applyFrameDeltaLocked(delta, &events)
	}
	a.pruneCombosLocked()
	return events
}

// SubmitEscape 在挣脱窗口内提交一次挣脱。
func (a *ThrowTechArbiter) SubmitEscape(sessionID string) (EscapeOutcome, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	session, ok := a.sessions[sessionID]
	if !ok {
		a.stats.Denied++
		return EscapeOutcome{SessionID: sessionID, Reason: "unknown_session"}, ErrUnknownSession
	}
	if session.State == stateWindup {
		a.stats.Denied++
		return EscapeOutcome{SessionID: sessionID, Reason: "not_grabbed"}, ErrNotGrabbed
	}
	if session.State != stateGrabbed || session.EscapeWindowRemaining <= 0 {
		a.stats.Denied++
		return EscapeOutcome{SessionID: sessionID, Reason: "window_closed"}, ErrEscapeWindowClosed
	}

	charge := a.charges[session.TargetID]
	if charge <= 0 {
		a.stats.Denied++
		return EscapeOutcome{SessionID: sessionID, Reason: "no_charge"}, ErrNoEscapeCharge
	}

	a.charges[session.TargetID] = charge - 1
	session.State = stateSeparation
	session.EscapeWindowRemaining = 0
	session.SeparationRemaining = a.cfg.SeparationFrames
	delete(a.combos, session.TargetID)
	a.stats.Escapes++
	return EscapeOutcome{
		SessionID:        sessionID,
		Escaped:          true,
		ChargesRemaining: charge - 1,
		Reason:           "escaped",
	}, nil
}

// Resolve 在窗口过期后结算投技伤害与连投记录。
func (a *ThrowTechArbiter) Resolve(sessionID string) (ThrowOutcome, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	session, ok := a.sessions[sessionID]
	if !ok {
		a.stats.Denied++
		return ThrowOutcome{SessionID: sessionID, Reason: "unknown_session"}, ErrUnknownSession
	}

	switch session.State {
	case stateWindup:
		a.stats.Denied++
		return ThrowOutcome{SessionID: sessionID, Reason: "not_grabbed"}, ErrNotGrabbed
	case stateGrabbed:
		if a.tick <= session.GrabbedTick {
			a.stats.Denied++
			return ThrowOutcome{SessionID: sessionID, Reason: "window_open"}, ErrWindowOpen
		}
		a.advanceLocked(session.EscapeWindowRemaining)
		session = a.sessions[sessionID]
		if session.State != stateExpired {
			a.stats.Denied++
			return ThrowOutcome{SessionID: sessionID, Reason: "window_open"}, ErrWindowOpen
		}
	case stateExpired:
	default:
		a.stats.Denied++
		return ThrowOutcome{SessionID: sessionID, Reason: "not_resolvable"}, ErrNotResolvable
	}

	session.State = stateResolved
	session.EscapeWindowRemaining = 0
	if a.cfg.CooldownFrames > 0 {
		a.cooldowns[session.AttackerID] = a.cfg.CooldownFrames
	} else {
		delete(a.cooldowns, session.AttackerID)
	}
	a.combos[session.TargetID] = comboRecord{count: session.ComboCount, lastTick: a.tick}
	a.stats.Throws++
	return ThrowOutcome{
		SessionID:  sessionID,
		Resolved:   true,
		Escaped:    false,
		Damage:     session.Damage,
		ComboCount: session.ComboCount,
		Cooldown:   a.cfg.CooldownFrames,
		Reason:     "throw",
	}, nil
}

// Session 查询会话状态副本。
func (a *ThrowTechArbiter) Session(id string) (ThrowSession, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	session, ok := a.sessions[id]
	if !ok {
		return ThrowSession{}, false
	}
	return *session, true
}

// Cooldown 返回攻击方的投技冷却剩余帧。
func (a *ThrowTechArbiter) Cooldown(attackerID string) int {
	a.mu.Lock()
	defer a.mu.Unlock()
	cooldown := a.cooldowns[attackerID]
	if cooldown < 0 {
		return 0
	}
	return cooldown
}

// TargetCombo 返回目标当前仍然有效的连投次数。
func (a *ThrowTechArbiter) TargetCombo(targetID string) int {
	a.mu.Lock()
	defer a.mu.Unlock()
	record, ok := a.combos[targetID]
	if !ok {
		return 0
	}
	if a.tick-record.lastTick > a.cfg.ComboWindowFrames {
		delete(a.combos, targetID)
		return 0
	}
	return record.count
}

// Stats 返回投技统计副本。
func (a *ThrowTechArbiter) Stats() ThrowStats {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.stats
}

// Snapshot 输出包含窗口剩余帧、冷却与连投记录的绝对快照。
func (a *ThrowTechArbiter) Snapshot() ([]byte, error) {
	a.mu.Lock()
	snapshot := snapshotFromArbiterLocked(a)
	a.mu.Unlock()
	return json.Marshal(snapshot)
}

// Restore 用快照整体替换状态。
func (a *ThrowTechArbiter) Restore(data []byte) error {
	if len(data) == 0 {
		return ErrBadSnapshot
	}
	var snapshot arbiterSnapshot
	if err := json.Unmarshal(data, &snapshot); err != nil {
		return ErrBadSnapshot
	}
	state, err := validateSnapshot(snapshot)
	if err != nil {
		return ErrBadSnapshot
	}

	a.mu.Lock()
	defer a.mu.Unlock()
	a.cfg = state.cfg
	a.tick = state.tick
	a.order = state.order
	a.sessions = state.sessions
	a.cooldowns = state.cooldowns
	a.combos = state.combos
	a.charges = state.charges
	a.stats = state.stats
	return nil
}

type arbiterSnapshot struct {
	Version   int                        `json:"version"`
	Config    ThrowConfig                `json:"config"`
	Tick      int                        `json:"tick"`
	Order     []string                   `json:"order"`
	Sessions  map[string]snapshotSession `json:"sessions"`
	Cooldowns map[string]int             `json:"cooldowns"`
	Combos    map[string]snapshotCombo   `json:"combos"`
	Charges   map[string]int             `json:"charges"`
	Stats     ThrowStats                 `json:"stats"`
}

type snapshotSession struct {
	ID                    string `json:"id"`
	AttackerID            string `json:"attacker_id"`
	TargetID              string `json:"target_id"`
	State                 string `json:"state"`
	WindupRemaining       int    `json:"windup_remaining"`
	EscapeWindowRemaining int    `json:"escape_window_remaining"`
	SeparationRemaining   int    `json:"separation_remaining"`
	ComboCount            int    `json:"combo_count"`
	Damage                int    `json:"damage"`
	StartedTick           int    `json:"started_tick"`
	GrabbedTick           int    `json:"grabbed_tick"`
	TargetGrabbable       bool   `json:"target_grabbable"`
	TargetSuperArmor      bool   `json:"target_super_armor"`
}

type snapshotCombo struct {
	Count    int `json:"count"`
	LastTick int `json:"last_tick"`
}

type restoredArbiterState struct {
	cfg       ThrowConfig
	tick      int
	order     []string
	sessions  map[string]*ThrowSession
	cooldowns map[string]int
	combos    map[string]comboRecord
	charges   map[string]int
	stats     ThrowStats
}

func validateConfig(cfg ThrowConfig) error {
	if cfg.WindupFrames <= 0 ||
		cfg.BaseEscapeWindow < 0 ||
		cfg.MaxEscapeWindow < cfg.BaseEscapeWindow ||
		cfg.WindowGrowthPerCombo < 0 ||
		cfg.ThrowDamage < 0 ||
		cfg.DamageStepPerCombo < 0 ||
		cfg.MinThrowDamage < 0 ||
		cfg.MinThrowDamage > cfg.ThrowDamage ||
		cfg.CooldownFrames < 0 ||
		cfg.ComboWindowFrames < 0 ||
		cfg.SeparationFrames < 0 ||
		cfg.EscapeCharges < 0 {
		return ErrInvalidConfig
	}
	return nil
}

func snapshotFromArbiterLocked(a *ThrowTechArbiter) arbiterSnapshot {
	order := make([]string, len(a.order))
	copy(order, a.order)

	sessions := make(map[string]snapshotSession, len(a.sessions))
	for id, session := range a.sessions {
		sessions[id] = snapshotSession{
			ID:                    session.ID,
			AttackerID:            session.AttackerID,
			TargetID:              session.TargetID,
			State:                 session.State,
			WindupRemaining:       session.WindupRemaining,
			EscapeWindowRemaining: session.EscapeWindowRemaining,
			SeparationRemaining:   session.SeparationRemaining,
			ComboCount:            session.ComboCount,
			Damage:                session.Damage,
			StartedTick:           session.StartedTick,
			GrabbedTick:           session.GrabbedTick,
			TargetGrabbable:       session.targetGrabbable,
			TargetSuperArmor:      session.targetSuperArmor,
		}
	}

	cooldowns := make(map[string]int, len(a.cooldowns))
	for id, frames := range a.cooldowns {
		cooldowns[id] = frames
	}
	combos := make(map[string]snapshotCombo, len(a.combos))
	for id, record := range a.combos {
		combos[id] = snapshotCombo{Count: record.count, LastTick: record.lastTick}
	}
	charges := make(map[string]int, len(a.charges))
	for id, count := range a.charges {
		charges[id] = count
	}

	return arbiterSnapshot{
		Version:   1,
		Config:    a.cfg,
		Tick:      a.tick,
		Order:     order,
		Sessions:  sessions,
		Cooldowns: cooldowns,
		Combos:    combos,
		Charges:   charges,
		Stats:     a.stats,
	}
}

func validateSnapshot(snapshot arbiterSnapshot) (*restoredArbiterState, error) {
	if snapshot.Version != 1 || snapshot.Tick < 0 {
		return nil, ErrBadSnapshot
	}
	if err := validateConfig(snapshot.Config); err != nil {
		return nil, ErrBadSnapshot
	}
	if !nonNegativeStats(snapshot.Stats) {
		return nil, ErrBadSnapshot
	}
	if snapshot.Sessions == nil {
		snapshot.Sessions = make(map[string]snapshotSession)
	}
	if snapshot.Cooldowns == nil {
		snapshot.Cooldowns = make(map[string]int)
	}
	if snapshot.Combos == nil {
		snapshot.Combos = make(map[string]snapshotCombo)
	}
	if snapshot.Charges == nil {
		snapshot.Charges = make(map[string]int)
	}
	if snapshot.Order == nil {
		snapshot.Order = make([]string, 0)
	}

	state := &restoredArbiterState{
		cfg:       snapshot.Config,
		tick:      snapshot.Tick,
		order:     make([]string, 0, len(snapshot.Order)),
		sessions:  make(map[string]*ThrowSession, len(snapshot.Sessions)),
		cooldowns: make(map[string]int, len(snapshot.Cooldowns)),
		combos:    make(map[string]comboRecord, len(snapshot.Combos)),
		charges:   make(map[string]int, len(snapshot.Charges)),
		stats:     snapshot.Stats,
	}

	seenOrder := make(map[string]bool, len(snapshot.Order))
	for _, id := range snapshot.Order {
		if id == "" || seenOrder[id] {
			return nil, ErrBadSnapshot
		}
		if _, ok := snapshot.Sessions[id]; !ok {
			return nil, ErrBadSnapshot
		}
		seenOrder[id] = true
		state.order = append(state.order, id)
	}
	if len(state.order) != len(snapshot.Sessions) {
		return nil, ErrBadSnapshot
	}

	busyTargets := make(map[string]string)
	for key, data := range snapshot.Sessions {
		session, err := validateSnapshotSession(key, data, snapshot.Tick)
		if err != nil {
			return nil, err
		}
		state.sessions[key] = session
		if targetStateBusy(session.State) {
			if previous, ok := busyTargets[session.TargetID]; ok && previous != key {
				return nil, ErrBadSnapshot
			}
			busyTargets[session.TargetID] = key
		}
	}

	for id, frames := range snapshot.Cooldowns {
		if id == "" || frames < 0 {
			return nil, ErrBadSnapshot
		}
		if frames > 0 {
			state.cooldowns[id] = frames
		}
	}
	for id, record := range snapshot.Combos {
		if id == "" || record.Count < 0 || record.LastTick < 0 || record.LastTick > snapshot.Tick {
			return nil, ErrBadSnapshot
		}
		state.combos[id] = comboRecord{count: record.Count, lastTick: record.LastTick}
	}
	for id, count := range snapshot.Charges {
		if id == "" || count < 0 {
			return nil, ErrBadSnapshot
		}
		state.charges[id] = count
	}
	return state, nil
}

func validateSnapshotSession(key string, data snapshotSession, tick int) (*ThrowSession, error) {
	if key == "" || data.ID != key || data.AttackerID == "" || data.TargetID == "" {
		return nil, ErrBadSnapshot
	}
	if !validSessionState(data.State) ||
		data.WindupRemaining < 0 ||
		data.EscapeWindowRemaining < 0 ||
		data.SeparationRemaining < 0 ||
		data.ComboCount < 0 ||
		data.Damage < 0 ||
		data.StartedTick < 0 ||
		data.StartedTick > tick ||
		data.GrabbedTick < 0 ||
		data.GrabbedTick > tick {
		return nil, ErrBadSnapshot
	}

	switch data.State {
	case stateWindup:
		if data.WindupRemaining <= 0 || data.EscapeWindowRemaining != 0 || data.SeparationRemaining != 0 || data.GrabbedTick != 0 {
			return nil, ErrBadSnapshot
		}
	case stateGrabbed:
		if data.WindupRemaining != 0 || data.SeparationRemaining != 0 || data.GrabbedTick < data.StartedTick {
			return nil, ErrBadSnapshot
		}
	case stateExpired, stateResolved:
		if data.WindupRemaining != 0 || data.EscapeWindowRemaining != 0 || data.SeparationRemaining != 0 || data.GrabbedTick < data.StartedTick {
			return nil, ErrBadSnapshot
		}
	case stateSeparation, stateSeparated:
		if data.WindupRemaining != 0 || data.EscapeWindowRemaining != 0 || data.GrabbedTick < data.StartedTick {
			return nil, ErrBadSnapshot
		}
	case stateImmune, stateRejected:
		if data.WindupRemaining != 0 || data.EscapeWindowRemaining != 0 || data.SeparationRemaining != 0 || data.GrabbedTick != 0 {
			return nil, ErrBadSnapshot
		}
	}

	return &ThrowSession{
		ID:                    data.ID,
		AttackerID:            data.AttackerID,
		TargetID:              data.TargetID,
		State:                 data.State,
		WindupRemaining:       data.WindupRemaining,
		EscapeWindowRemaining: data.EscapeWindowRemaining,
		SeparationRemaining:   data.SeparationRemaining,
		ComboCount:            data.ComboCount,
		Damage:                data.Damage,
		StartedTick:           data.StartedTick,
		GrabbedTick:           data.GrabbedTick,
		targetGrabbable:       data.TargetGrabbable,
		targetSuperArmor:      data.TargetSuperArmor,
	}, nil
}

func nonNegativeStats(stats ThrowStats) bool {
	return stats.Begins >= 0 &&
		stats.Grabs >= 0 &&
		stats.Escapes >= 0 &&
		stats.Throws >= 0 &&
		stats.Immune >= 0 &&
		stats.Rejected >= 0 &&
		stats.Denied >= 0
}

func validSessionState(state string) bool {
	switch state {
	case stateWindup, stateGrabbed, stateExpired, stateSeparation, stateSeparated, stateImmune, stateRejected, stateResolved:
		return true
	default:
		return false
	}
}

func targetStateBusy(state string) bool {
	switch state {
	case stateWindup, stateGrabbed, stateExpired, stateSeparation:
		return true
	default:
		return false
	}
}

func (a *ThrowTechArbiter) targetBusyLocked(targetID string) bool {
	for _, id := range a.order {
		session, ok := a.sessions[id]
		if ok && session.TargetID == targetID && targetStateBusy(session.State) {
			return true
		}
	}
	return false
}

func (a *ThrowTechArbiter) advanceCooldownsLocked(delta int) {
	for id, frames := range a.cooldowns {
		if frames <= delta {
			delete(a.cooldowns, id)
			continue
		}
		a.cooldowns[id] = frames - delta
	}
}

func (a *ThrowTechArbiter) nextTransitionDelayLocked(limit int) int {
	delay := 0
	for _, id := range a.order {
		session, ok := a.sessions[id]
		if !ok {
			continue
		}
		frames := transitionDelay(session)
		if frames <= 0 {
			continue
		}
		if delay == 0 || frames < delay {
			delay = frames
		}
	}
	if delay == 0 {
		return limit
	}
	if delay > limit {
		return limit
	}
	return delay
}

func transitionDelay(session *ThrowSession) int {
	var frames int
	switch session.State {
	case stateWindup:
		frames = session.WindupRemaining
	case stateGrabbed:
		frames = session.EscapeWindowRemaining
	case stateSeparation:
		frames = session.SeparationRemaining
	default:
		return 0
	}
	if frames <= 0 {
		return 1
	}
	return frames
}

func (a *ThrowTechArbiter) applyFrameDeltaLocked(delta int, events *[]ThrowEvent) {
	for _, id := range a.order {
		session, ok := a.sessions[id]
		if !ok {
			continue
		}
		switch session.State {
		case stateWindup:
			session.WindupRemaining -= delta
			if session.WindupRemaining <= 0 {
				session.WindupRemaining = 0
				a.grabOrRejectLocked(session, events)
			}
		case stateGrabbed:
			session.EscapeWindowRemaining -= delta
			if session.EscapeWindowRemaining <= 0 {
				session.EscapeWindowRemaining = 0
				session.State = stateExpired
				*events = append(*events, ThrowEvent{
					SessionID: session.ID,
					Kind:      stateExpired,
					Tick:      a.tick,
					Detail:    "escape window closed",
				})
			}
		case stateSeparation:
			session.SeparationRemaining -= delta
			if session.SeparationRemaining <= 0 {
				session.SeparationRemaining = 0
				session.State = stateSeparated
				*events = append(*events, ThrowEvent{
					SessionID: session.ID,
					Kind:      stateSeparated,
					Tick:      a.tick,
					Detail:    "separation complete",
				})
			}
		}
	}
}

func (a *ThrowTechArbiter) grabOrRejectLocked(session *ThrowSession, events *[]ThrowEvent) {
	switch {
	case session.targetSuperArmor:
		session.State = stateImmune
		a.stats.Immune++
		*events = append(*events, ThrowEvent{
			SessionID: session.ID,
			Kind:      stateImmune,
			Tick:      a.tick,
			Detail:    "super armor",
		})
	case !session.targetGrabbable:
		session.State = stateRejected
		a.stats.Rejected++
		*events = append(*events, ThrowEvent{
			SessionID: session.ID,
			Kind:      stateRejected,
			Tick:      a.tick,
			Detail:    "target not grabbable",
		})
	default:
		combo := a.nextComboLocked(session.TargetID)
		session.State = stateGrabbed
		session.ComboCount = combo
		session.Damage = comboDamage(a.cfg, combo)
		session.EscapeWindowRemaining = comboEscapeWindow(a.cfg, combo)
		session.GrabbedTick = a.tick
		if _, ok := a.charges[session.TargetID]; !ok {
			a.charges[session.TargetID] = a.cfg.EscapeCharges
		}
		a.stats.Grabs++
		*events = append(*events, ThrowEvent{
			SessionID: session.ID,
			Kind:      stateGrabbed,
			Tick:      a.tick,
			Detail:    fmt.Sprintf("combo=%d window=%d damage=%d", combo, session.EscapeWindowRemaining, session.Damage),
		})
	}
}

func (a *ThrowTechArbiter) nextComboLocked(targetID string) int {
	record, ok := a.combos[targetID]
	if !ok || a.tick < record.lastTick || a.tick-record.lastTick > a.cfg.ComboWindowFrames || record.count <= 0 {
		delete(a.combos, targetID)
		return 1
	}
	if record.count == maxIntValue {
		return maxIntValue
	}
	return record.count + 1
}

func comboEscapeWindow(cfg ThrowConfig, combo int) int {
	if combo <= 1 || cfg.WindowGrowthPerCombo == 0 {
		if cfg.BaseEscapeWindow > cfg.MaxEscapeWindow {
			return cfg.MaxEscapeWindow
		}
		return cfg.BaseEscapeWindow
	}
	steps := combo - 1
	if steps > (cfg.MaxEscapeWindow-cfg.BaseEscapeWindow)/cfg.WindowGrowthPerCombo {
		return cfg.MaxEscapeWindow
	}
	return cfg.BaseEscapeWindow + steps*cfg.WindowGrowthPerCombo
}

func comboDamage(cfg ThrowConfig, combo int) int {
	if combo <= 1 || cfg.DamageStepPerCombo == 0 {
		return cfg.ThrowDamage
	}
	steps := combo - 1
	availableSteps := (cfg.ThrowDamage - cfg.MinThrowDamage) / cfg.DamageStepPerCombo
	if steps > availableSteps {
		return cfg.MinThrowDamage
	}
	return cfg.ThrowDamage - steps*cfg.DamageStepPerCombo
}

func (a *ThrowTechArbiter) pruneCombosLocked() {
	for targetID, record := range a.combos {
		if a.tick < record.lastTick || a.tick-record.lastTick > a.cfg.ComboWindowFrames {
			delete(a.combos, targetID)
		}
	}
}

const maxIntValue = int(^uint(0) >> 1)

func saturatingAdd(left, right int) int {
	if right > maxIntValue-left {
		return maxIntValue
	}
	return left + right
}
