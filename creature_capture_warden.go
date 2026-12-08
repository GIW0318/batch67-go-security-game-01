package task

import (
	"encoding/json"
	"errors"
	"strings"
	"sync"
)

// Errors reported while registering creatures, starting captures and
// resolving shakes.
var (
	ErrInvalidRequest  = errors.New("invalid request")
	ErrCreatureExists  = errors.New("creature already registered")
	ErrCreatureUnknown = errors.New("creature unknown")
	ErrPlayerExists    = errors.New("player already registered")
	ErrPlayerUnknown   = errors.New("player unknown")
	ErrToolExists      = errors.New("tool already registered")
	ErrToolUnknown     = errors.New("tool unknown")
	ErrToolExhausted   = errors.New("tool has no charges")
	ErrNotWeakened     = errors.New("creature is not weakened enough")
	ErrCreatureImmune  = errors.New("creature is immune to capture")
	ErrTargetOccupied  = errors.New("creature is already occupied")
	ErrAlreadyCaptured = errors.New("creature already captured")
	ErrCooldown        = errors.New("creature is in capture cooldown")
	ErrNotOccupant     = errors.New("player does not hold the capture")
	ErrShakeOrder      = errors.New("shake index out of order")
	ErrBadSnapshot     = errors.New("malformed capture snapshot")
)

// CaptureConfig carries the weaken threshold, the shake count, the failure
// compensation and the cooldown of one capture setup.
type CaptureConfig struct {
	WeakenPercent    int
	MaxShakes        int
	CompensationStep int
	CompensationCap  int
	CooldownFrames   int
	StatusBonus      int
	RankGapBonus     int
}

// CaptureSession is one occupied capture attempt.
type CaptureSession struct {
	CreatureID   string
	PlayerID     string
	ToolID       string
	CaptureValue int
	NextShake    int
}

// ShakeResult is the outcome of one shake check.
type ShakeResult struct {
	CreatureID   string
	ShakeIndex   int
	Passed       bool
	Captured     bool
	Escaped      bool
	CaptureValue int
	NextShake    int
	Cooldown     int
}

// CaptureStats reports accepted and rejected capture actions.
type CaptureStats struct {
	Initiations int
	Captures    int
	Escapes     int
	Shakes      int
	Releases    int
	Rejected    int
	Frames      int
}

type creatureState struct {
	rank       int
	health     int
	status     string
	captured   bool
	cooldown   int
	failures   int
	generation uint64
}

type toolState struct {
	multiplier int
	charges    int
}

type sessionRecord struct {
	session    CaptureSession
	generation uint64
}

type creatureSnapshot struct {
	Rank       int    `json:"rank"`
	Health     int    `json:"health"`
	Status     string `json:"status,omitempty"`
	Captured   bool   `json:"captured,omitempty"`
	Cooldown   int    `json:"cooldown,omitempty"`
	Failures   int    `json:"failures,omitempty"`
	Generation uint64 `json:"generation,omitempty"`
}

type toolSnapshot struct {
	Multiplier int `json:"multiplier"`
	Charges    int `json:"charges"`
}

type sessionSnapshot struct {
	CreatureID   string `json:"creature_id"`
	PlayerID     string `json:"player_id"`
	ToolID       string `json:"tool_id"`
	CaptureValue int    `json:"capture_value"`
	NextShake    int    `json:"next_shake"`
	Generation   uint64 `json:"generation"`
}

type captureSnapshot struct {
	Version     int                         `json:"version"`
	Config      CaptureConfig               `json:"config"`
	Creatures   map[string]creatureSnapshot `json:"creatures"`
	Players     map[string]int              `json:"players"`
	Tools       map[string]toolSnapshot     `json:"tools"`
	Sessions    map[string]sessionSnapshot  `json:"sessions"`
	Stats       CaptureStats                `json:"stats"`
	Generation  uint64                      `json:"generation"`
	StateWrites int64                       `json:"state_writes"`
}

// CreatureCaptureWarden owns creature health, tool charges, capture
// occupations and the deterministic shake sequence.
type CreatureCaptureWarden struct {
	mu          sync.Mutex
	cfg         CaptureConfig
	creatures   map[string]*creatureState
	players     map[string]int
	tools       map[string]*toolState
	sessions    map[string]sessionRecord
	stats       CaptureStats
	generation  uint64
	stateWrites int64
}

// NewCreatureCaptureWarden builds an empty warden with the given limits.
func NewCreatureCaptureWarden(cfg CaptureConfig) *CreatureCaptureWarden {
	return &CreatureCaptureWarden{
		cfg:       cfg,
		creatures: make(map[string]*creatureState),
		players:   make(map[string]int),
		tools:     make(map[string]*toolState),
		sessions:  make(map[string]sessionRecord),
	}
}

// Config returns the limits the warden was built with.
func (w *CreatureCaptureWarden) Config() CaptureConfig {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.cfg
}

// RuntimeStateWrites returns authoritative capture-state writes recorded since
// the last reset. Diagnostic counters are deliberately excluded: they are not
// part of the occupied-target state.
func (w *CreatureCaptureWarden) RuntimeStateWrites() int64 {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.stateWrites
}

// StateWrites returns the runtime capture-state write counter.
func (w *CreatureCaptureWarden) StateWrites() int64 {
	return w.RuntimeStateWrites()
}

// StateWriteCount returns the runtime capture-state write counter.
func (w *CreatureCaptureWarden) StateWriteCount() int64 {
	return w.RuntimeStateWrites()
}

// ResetRuntimeStateWrites clears the runtime state-write counter.
func (w *CreatureCaptureWarden) ResetRuntimeStateWrites() {
	w.mu.Lock()
	w.stateWrites = 0
	w.mu.Unlock()
}

// ResetStateWrites clears the runtime capture-state write counter.
func (w *CreatureCaptureWarden) ResetStateWrites() {
	w.ResetRuntimeStateWrites()
}

// RegisterCreature adds one creature with its rank and full health.
func (w *CreatureCaptureWarden) RegisterCreature(creatureID string, rank int) error {
	if strings.TrimSpace(creatureID) == "" || rank < 0 {
		return ErrInvalidRequest
	}

	w.mu.Lock()
	defer w.mu.Unlock()
	if _, ok := w.creatures[creatureID]; ok {
		return ErrCreatureExists
	}
	w.creatures[creatureID] = &creatureState{rank: rank, health: 100}
	return nil
}

// RegisterPlayer adds one player with its rank.
func (w *CreatureCaptureWarden) RegisterPlayer(playerID string, rank int) error {
	if strings.TrimSpace(playerID) == "" || rank < 0 {
		return ErrInvalidRequest
	}

	w.mu.Lock()
	defer w.mu.Unlock()
	if _, ok := w.players[playerID]; ok {
		return ErrPlayerExists
	}
	w.players[playerID] = rank
	return nil
}

// RegisterTool adds one capture tool with its multiplier and charge count.
func (w *CreatureCaptureWarden) RegisterTool(toolID string, multiplier, charges int) error {
	if strings.TrimSpace(toolID) == "" || multiplier < 0 || charges <= 0 {
		return ErrInvalidRequest
	}

	w.mu.Lock()
	defer w.mu.Unlock()
	if _, ok := w.tools[toolID]; ok {
		return ErrToolExists
	}
	w.tools[toolID] = &toolState{multiplier: multiplier, charges: charges}
	return nil
}

// SetHealth sets the remaining health percentage of one creature.
func (w *CreatureCaptureWarden) SetHealth(creatureID string, hpPercent int) error {
	if strings.TrimSpace(creatureID) == "" {
		return ErrInvalidRequest
	}

	w.mu.Lock()
	defer w.mu.Unlock()
	creature, ok := w.creatures[creatureID]
	if !ok {
		return ErrCreatureUnknown
	}
	if hpPercent < 0 || hpPercent > 100 {
		return ErrInvalidRequest
	}
	creature.health = hpPercent
	return nil
}

// SetStatus sets the current status of one creature.
func (w *CreatureCaptureWarden) SetStatus(creatureID, status string) error {
	status = strings.TrimSpace(status)
	if strings.TrimSpace(creatureID) == "" || status == "" {
		return ErrInvalidRequest
	}

	w.mu.Lock()
	defer w.mu.Unlock()
	creature, ok := w.creatures[creatureID]
	if !ok {
		return ErrCreatureUnknown
	}
	creature.status = status
	return nil
}

// ToolCharges returns the remaining charges of one tool.
func (w *CreatureCaptureWarden) ToolCharges(toolID string) int {
	w.mu.Lock()
	defer w.mu.Unlock()
	tool, ok := w.tools[toolID]
	if !ok {
		return 0
	}
	return tool.charges
}

// CaptureValue computes the capture value of one attempt without consuming
// anything.
func (w *CreatureCaptureWarden) CaptureValue(creatureID, playerID, toolID string) (int, error) {
	if strings.TrimSpace(creatureID) == "" || strings.TrimSpace(playerID) == "" || strings.TrimSpace(toolID) == "" {
		return 0, ErrInvalidRequest
	}

	w.mu.Lock()
	defer w.mu.Unlock()

	creature, playerRank, tool, err := w.resolveAttempt(creatureID, playerID, toolID)
	if err != nil {
		return 0, err
	}
	if err := w.validatePreview(creature); err != nil {
		return 0, err
	}
	return w.captureValueLocked(creature, playerRank, tool), nil
}

// Initiate occupies one weakened creature and consumes one tool charge in the
// same step.
func (w *CreatureCaptureWarden) Initiate(creatureID, playerID, toolID string) (CaptureSession, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	if strings.TrimSpace(creatureID) == "" || strings.TrimSpace(playerID) == "" || strings.TrimSpace(toolID) == "" {
		return CaptureSession{}, w.reject(ErrInvalidRequest)
	}

	creature, playerRank, tool, err := w.resolveAttempt(creatureID, playerID, toolID)
	if err != nil {
		return CaptureSession{}, w.reject(err)
	}
	if err := w.validateAttempt(creatureID, creature, tool); err != nil {
		return CaptureSession{}, w.reject(err)
	}

	value := w.captureValueLocked(creature, playerRank, tool)
	tool.charges--
	w.generation++
	record := sessionRecord{
		session: CaptureSession{
			CreatureID:   creatureID,
			PlayerID:     playerID,
			ToolID:       toolID,
			CaptureValue: value,
			NextShake:    1,
		},
		generation: w.generation,
	}
	w.sessions[creatureID] = record
	w.stats.Initiations++
	// One write for the authoritative tool balance and one for the occupation.
	w.stateWrites += 2
	return record.session, nil
}

// Shake resolves one shake check for the current occupant.
func (w *CreatureCaptureWarden) Shake(creatureID, playerID string, shakeIndex int) (ShakeResult, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	if strings.TrimSpace(creatureID) == "" || strings.TrimSpace(playerID) == "" {
		return ShakeResult{}, w.reject(ErrInvalidRequest)
	}

	creature, ok := w.creatures[creatureID]
	if !ok {
		return ShakeResult{}, w.reject(ErrCreatureUnknown)
	}
	if _, ok := w.players[playerID]; !ok {
		return ShakeResult{}, w.reject(ErrPlayerUnknown)
	}

	record, ok := w.sessions[creatureID]
	if !ok {
		switch {
		case creature.captured:
			return ShakeResult{}, w.reject(ErrAlreadyCaptured)
		case creature.cooldown > 0:
			return ShakeResult{}, w.reject(ErrCooldown)
		default:
			return ShakeResult{}, w.reject(ErrTargetOccupied)
		}
	}
	if record.session.PlayerID != playerID {
		return ShakeResult{}, w.reject(ErrNotOccupant)
	}
	if shakeIndex != record.session.NextShake {
		return ShakeResult{}, w.reject(ErrShakeOrder)
	}

	w.stats.Shakes++
	passed := w.shakePassLocked(record.session.CaptureValue, shakeIndex)
	if !passed {
		creature.failures++
		creature.captured = false
		creature.cooldown = w.cfg.CooldownFrames
		creature.generation = w.nextGeneration()
		delete(w.sessions, creatureID)
		w.stats.Escapes++
		w.stateWrites += 2
		return ShakeResult{
			CreatureID:   creatureID,
			ShakeIndex:   shakeIndex,
			Passed:       false,
			Captured:     false,
			Escaped:      true,
			CaptureValue: record.session.CaptureValue,
			NextShake:    0,
			Cooldown:     w.cfg.CooldownFrames,
		}, nil
	}

	nextShake := shakeIndex + 1
	captured := shakeIndex >= w.cfg.MaxShakes
	if captured {
		creature.captured = true
		creature.cooldown = 0
		creature.failures = 0
		creature.generation = w.nextGeneration()
		delete(w.sessions, creatureID)
		w.stats.Captures++
		w.stateWrites += 2
		nextShake = 0
	} else {
		record.session.NextShake = nextShake
		w.sessions[creatureID] = record
		w.stateWrites++
	}

	return ShakeResult{
		CreatureID:   creatureID,
		ShakeIndex:   shakeIndex,
		Passed:       true,
		Captured:     captured,
		Escaped:      false,
		CaptureValue: record.session.CaptureValue,
		NextShake:    nextShake,
		Cooldown:     0,
	}, nil
}

// Release drops one occupation without capturing the creature.
func (w *CreatureCaptureWarden) Release(creatureID, playerID string) error {
	w.mu.Lock()
	defer w.mu.Unlock()

	if strings.TrimSpace(creatureID) == "" || strings.TrimSpace(playerID) == "" {
		return w.reject(ErrInvalidRequest)
	}

	creature, ok := w.creatures[creatureID]
	if !ok {
		return w.reject(ErrCreatureUnknown)
	}
	if _, ok := w.players[playerID]; !ok {
		return w.reject(ErrPlayerUnknown)
	}

	record, ok := w.sessions[creatureID]
	if !ok {
		if creature.captured {
			return w.reject(ErrAlreadyCaptured)
		}
		return w.reject(ErrTargetOccupied)
	}
	if record.session.PlayerID != playerID {
		return w.reject(ErrNotOccupant)
	}

	delete(w.sessions, creatureID)
	creature.generation = w.nextGeneration()
	w.stats.Releases++
	w.stateWrites++
	return nil
}

// Session returns the current occupation of one creature.
func (w *CreatureCaptureWarden) Session(creatureID string) (CaptureSession, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	record, ok := w.sessions[creatureID]
	if !ok {
		return CaptureSession{}, false
	}
	return record.session, true
}

// AdvanceFrame advances capture cooldowns by the given number of frames.
func (w *CreatureCaptureWarden) AdvanceFrame(frames int) (int, error) {
	if frames < 0 {
		return 0, ErrInvalidRequest
	}

	w.mu.Lock()
	defer w.mu.Unlock()

	ended := 0
	if frames > 0 {
		for _, creature := range w.creatures {
			if creature.cooldown <= 0 {
				continue
			}
			if frames >= creature.cooldown {
				creature.cooldown = 0
				w.stateWrites++
				ended++
			} else {
				creature.cooldown -= frames
				w.stateWrites++
			}
		}
	}
	w.stats.Frames += frames
	return ended, nil
}

// Stats reports the capture counters of the warden.
func (w *CreatureCaptureWarden) Stats() CaptureStats {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.stats
}

// ShakePass reports whether one shake index passes for a capture value.
func (w *CreatureCaptureWarden) ShakePass(captureValue, shakeIndex int) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.shakePassLocked(captureValue, shakeIndex)
}

// Snapshot exports creatures, tools, occupations and failure compensation.
func (w *CreatureCaptureWarden) Snapshot() ([]byte, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	snapshot := captureSnapshot{
		Version:     1,
		Config:      w.cfg,
		Creatures:   make(map[string]creatureSnapshot, len(w.creatures)),
		Players:     make(map[string]int, len(w.players)),
		Tools:       make(map[string]toolSnapshot, len(w.tools)),
		Sessions:    make(map[string]sessionSnapshot, len(w.sessions)),
		Stats:       w.stats,
		Generation:  w.generation,
		StateWrites: w.stateWrites,
	}
	for id, creature := range w.creatures {
		snapshot.Creatures[id] = creatureSnapshot{
			Rank:       creature.rank,
			Health:     creature.health,
			Status:     creature.status,
			Captured:   creature.captured,
			Cooldown:   creature.cooldown,
			Failures:   creature.failures,
			Generation: creature.generation,
		}
	}
	for id, rank := range w.players {
		snapshot.Players[id] = rank
	}
	for id, tool := range w.tools {
		snapshot.Tools[id] = toolSnapshot{Multiplier: tool.multiplier, Charges: tool.charges}
	}
	for id, record := range w.sessions {
		snapshot.Sessions[id] = sessionSnapshot{
			CreatureID:   record.session.CreatureID,
			PlayerID:     record.session.PlayerID,
			ToolID:       record.session.ToolID,
			CaptureValue: record.session.CaptureValue,
			NextShake:    record.session.NextShake,
			Generation:   record.generation,
		}
	}
	return json.Marshal(snapshot)
}

// Restore replaces the whole warden state from a snapshot.
func (w *CreatureCaptureWarden) Restore(data []byte) error {
	if len(data) == 0 {
		return ErrBadSnapshot
	}

	var snapshot captureSnapshot
	if err := json.Unmarshal(data, &snapshot); err != nil || snapshot.Version != 1 {
		return ErrBadSnapshot
	}

	creatures := make(map[string]*creatureState, len(snapshot.Creatures))
	for id, creature := range snapshot.Creatures {
		if strings.TrimSpace(id) == "" || creature.Rank < 0 || creature.Health < 0 || creature.Health > 100 ||
			creature.Cooldown < 0 || creature.Failures < 0 {
			return ErrBadSnapshot
		}
		creatures[id] = &creatureState{
			rank:       creature.Rank,
			health:     creature.Health,
			status:     creature.Status,
			captured:   creature.Captured,
			cooldown:   creature.Cooldown,
			failures:   creature.Failures,
			generation: creature.Generation,
		}
	}

	players := make(map[string]int, len(snapshot.Players))
	for id, rank := range snapshot.Players {
		if strings.TrimSpace(id) == "" || rank < 0 {
			return ErrBadSnapshot
		}
		players[id] = rank
	}

	tools := make(map[string]*toolState, len(snapshot.Tools))
	for id, tool := range snapshot.Tools {
		if strings.TrimSpace(id) == "" || tool.Multiplier < 0 || tool.Charges < 0 {
			return ErrBadSnapshot
		}
		tools[id] = &toolState{multiplier: tool.Multiplier, charges: tool.Charges}
	}

	sessions := make(map[string]sessionRecord, len(snapshot.Sessions))
	effectiveConfig := snapshot.Config
	for id, session := range snapshot.Sessions {
		if strings.TrimSpace(id) == "" || id != session.CreatureID ||
			strings.TrimSpace(session.PlayerID) == "" || strings.TrimSpace(session.ToolID) == "" ||
			session.CaptureValue < 0 || session.NextShake < 1 {
			return ErrBadSnapshot
		}
		creature, ok := creatures[id]
		if !ok || creature.captured || creature.cooldown > 0 {
			return ErrBadSnapshot
		}
		if _, ok := players[session.PlayerID]; !ok {
			return ErrBadSnapshot
		}
		if _, ok := tools[session.ToolID]; !ok {
			return ErrBadSnapshot
		}
		if effectiveConfig.MaxShakes > 0 && session.NextShake > effectiveConfig.MaxShakes {
			return ErrBadSnapshot
		}
		sessions[id] = sessionRecord{
			session: CaptureSession{
				CreatureID:   session.CreatureID,
				PlayerID:     session.PlayerID,
				ToolID:       session.ToolID,
				CaptureValue: session.CaptureValue,
				NextShake:    session.NextShake,
			},
			generation: session.Generation,
		}
	}

	stats := snapshot.Stats
	if stats.Initiations < 0 || stats.Captures < 0 || stats.Escapes < 0 || stats.Shakes < 0 ||
		stats.Releases < 0 || stats.Rejected < 0 || stats.Frames < 0 {
		return ErrBadSnapshot
	}
	if snapshot.StateWrites < 0 {
		return ErrBadSnapshot
	}

	nextGeneration := snapshot.Generation
	for _, record := range sessions {
		if record.generation > nextGeneration {
			nextGeneration = record.generation
		}
	}

	w.mu.Lock()
	defer w.mu.Unlock()
	w.creatures = creatures
	w.players = players
	w.tools = tools
	w.sessions = sessions
	w.stats = stats
	w.cfg = effectiveConfig
	w.generation = nextGeneration
	w.stateWrites = snapshot.StateWrites
	return nil
}

func (w *CreatureCaptureWarden) resolveAttempt(creatureID, playerID, toolID string) (*creatureState, int, *toolState, error) {
	creature, ok := w.creatures[creatureID]
	if !ok {
		return nil, 0, nil, ErrCreatureUnknown
	}
	playerRank, ok := w.players[playerID]
	if !ok {
		return nil, 0, nil, ErrPlayerUnknown
	}
	tool, ok := w.tools[toolID]
	if !ok {
		return nil, 0, nil, ErrToolUnknown
	}
	return creature, playerRank, tool, nil
}

func (w *CreatureCaptureWarden) validateAttempt(creatureID string, creature *creatureState, tool *toolState) error {
	if creature.captured {
		return ErrAlreadyCaptured
	}
	if isImmuneStatus(creature.status) {
		return ErrCreatureImmune
	}
	if creature.cooldown > 0 {
		return ErrCooldown
	}
	if _, ok := w.sessions[creatureID]; ok {
		return ErrTargetOccupied
	}
	if creature.health >= w.cfg.WeakenPercent {
		return ErrNotWeakened
	}
	if tool.charges <= 0 {
		return ErrToolExhausted
	}
	return nil
}

func (w *CreatureCaptureWarden) validatePreview(creature *creatureState) error {
	if creature.captured {
		return ErrAlreadyCaptured
	}
	if isImmuneStatus(creature.status) {
		return ErrCreatureImmune
	}
	if creature.health >= w.cfg.WeakenPercent {
		return ErrNotWeakened
	}
	return nil
}

func (w *CreatureCaptureWarden) captureValueLocked(creature *creatureState, playerRank int, tool *toolState) int {
	value := creature.health + tool.multiplier
	if strings.TrimSpace(creature.status) != "" {
		value += w.cfg.StatusBonus
	}
	if playerRank > creature.rank {
		value += (playerRank - creature.rank) * w.cfg.RankGapBonus
	}
	value += w.compensationLocked(creature)
	return value
}

func (w *CreatureCaptureWarden) compensationLocked(creature *creatureState) int {
	if w.cfg.CompensationStep <= 0 || creature.failures <= 0 {
		return 0
	}
	compensation := w.cfg.CompensationStep * creature.failures
	if w.cfg.CompensationCap > 0 && compensation > w.cfg.CompensationCap {
		compensation = w.cfg.CompensationCap
	}
	return compensation
}

func (w *CreatureCaptureWarden) shakePassLocked(captureValue, shakeIndex int) bool {
	if captureValue < 0 || shakeIndex <= 0 || w.cfg.MaxShakes <= 0 || shakeIndex > w.cfg.MaxShakes {
		return false
	}
	required := shakeIndex * 100 / w.cfg.MaxShakes
	return captureValue >= required
}

func (w *CreatureCaptureWarden) reject(err error) error {
	w.stats.Rejected++
	return err
}

func (w *CreatureCaptureWarden) nextGeneration() uint64 {
	w.generation++
	return w.generation
}

func isImmuneStatus(status string) bool {
	return strings.EqualFold(strings.TrimSpace(status), "immune")
}
