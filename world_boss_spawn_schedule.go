package task

import (
	"encoding/json"
	"errors"
	"sync"
)

// errNotImplemented marks every operation whose behaviour still has to be
// supplied.
var errNotImplemented = errors.New("not implemented")

// Errors reported while defining bosses, opening spawn windows and joining
// them.
var (
	ErrInvalidArgument   = errors.New("invalid argument")
	ErrBossExists        = errors.New("boss already defined")
	ErrBossMissing       = errors.New("boss not found")
	ErrBossLimit         = errors.New("boss definition limit reached")
	ErrSpawnExists       = errors.New("spawn window already open")
	ErrSpawnMissing      = errors.New("spawn window not found")
	ErrSpawnLimit        = errors.New("spawn window limit reached")
	ErrSpawnCooldown     = errors.New("boss is still on spawn cooldown")
	ErrSpawnState        = errors.New("spawn window is not open")
	ErrParticipantExists = errors.New("player already joined the spawn window")
	ErrParticipantLimit  = errors.New("participation limit reached")
	ErrSpawnFull         = errors.New("spawn window is full")
	ErrBadSnapshot       = errors.New("malformed snapshot")
)

// Spawn window statuses kept by the schedule.
const (
	SpawnOpen   = "open"
	SpawnClosed = "closed"
)

// WorldBossConfig bounds one world boss schedule.
type WorldBossConfig struct {
	MaxBosses        int // boss definitions
	MaxSpawns        int // spawn windows
	MaxParticipants  int // participation records
	MaxCapacity      int // participants one spawn window may carry
	MaxSpawnsPerBoss int // spawn windows one boss may hold
	AuditBudget      int // boss index entries inspected by one audit pass
}

// BossSpec asks to define one world boss.
type BossSpec struct {
	BossID        string
	Capacity      int
	RespawnCycles uint64
	RewardUnits   int
}

// Boss is the visible definition of one world boss.
type Boss struct {
	BossID        string
	Capacity      int
	RespawnCycles uint64
	RewardUnits   int
	Version       uint64
	Sequence      uint64
	Generation    uint64
}

// Spawn is the visible state of one spawn window.
type Spawn struct {
	SpawnID    string
	BossID     string
	Cycle      uint64
	Capacity   int
	Joined     int
	Status     string
	Sequence   uint64
	Generation uint64
}

// SpawnReport is the outcome of opening one spawn window.
type SpawnReport struct {
	SpawnID    string
	BossID     string
	Cycle      uint64
	Capacity   int
	Joined     int
	Status     string
	BossSpawns int // spawn windows the boss holds after this spawn
	Generation uint64
}

// Participant is the visible record of one player joining one spawn window.
type Participant struct {
	SpawnID    string
	BossID     string
	PlayerID   string
	Sequence   uint64
	Generation uint64
}

// JoinReport is the outcome of joining one spawn window.
type JoinReport struct {
	SpawnID     string
	BossID      string
	PlayerID    string
	Joined      int
	Capacity    int
	Status      string
	PlayerJoins int // participation records the player holds after this join
	Generation  uint64
}

// BossSummary aggregates the spawn windows of one boss.
type BossSummary struct {
	BossID       string
	Spawns       int
	Open         int
	Closed       int
	Participants int
	Generation   uint64
}

// AuditReport is the outcome of one bounded boss index pass.
type AuditReport struct {
	Examined   int
	Repaired   int
	Retained   int
	BudgetLeft int
	Generation uint64
}

// ScheduleStats counts the activity of one world boss schedule.
type ScheduleStats struct {
	Bosses       int
	Spawns       int
	Open         int
	Closed       int
	Participants int
	Registered   int64
	Revised      int64
	Spawned      int64
	Closures     int64
	Joins        int64
	Rotations    int64
	Repaired     int64
	Rejected     int64
	Generation   uint64
}

// bossRecord is one boss definition plus its private spawn index.
type bossRecord struct {
	boss     Boss
	spawnIDs []string
	gen      uint64
}

// spawnRecord is one spawn window plus its private participant index.
type spawnRecord struct {
	spawn     Spawn
	playerIDs []string
	players   map[string]*Participant
}

// playerScheduleEntry is the private participation index of one player.
type playerScheduleEntry struct {
	spawnIDs []string
	gen      uint64
}

// WorldBossSpawnSchedule arbitrates boss definitions, spawn windows and
// participation together with the boss and player indexes over one shared
// generation and audit budget.
type WorldBossSpawnSchedule struct {
	cfg WorldBossConfig

	mu         sync.Mutex
	generation uint64
	sequence   uint64
	cursor     int
	bosses     map[string]*bossRecord
	bossIDs    []string
	spawns     map[string]*spawnRecord
	spawnIDs   []string
	players    map[string]*playerScheduleEntry
	playerIDs  []string
	lastAudit  AuditReport
	stats      ScheduleStats
}

// NewWorldBossSpawnSchedule builds a usable, empty schedule with the given
// bounds. The schedule starts at generation 1.
func NewWorldBossSpawnSchedule(cfg WorldBossConfig) *WorldBossSpawnSchedule {
	return &WorldBossSpawnSchedule{
		cfg:        cfg,
		generation: 1,
		bosses:     make(map[string]*bossRecord),
		spawns:     make(map[string]*spawnRecord),
		players:    make(map[string]*playerScheduleEntry),
		stats:      ScheduleStats{Generation: 1},
	}
}

// Config returns the bounds the schedule was built with.
func (s *WorldBossSpawnSchedule) Config() WorldBossConfig {
	return s.cfg
}

// Configure replaces the bounds, advances the generation and leaves every boss,
// spawn window and participation record in place. Invalid bounds are rejected
// unchanged.
func (s *WorldBossSpawnSchedule) Configure(cfg WorldBossConfig) error {
	return errNotImplemented
}

// Generation reports the current schedule generation.
func (s *WorldBossSpawnSchedule) Generation() uint64 {
	return s.generation
}

// RotateGeneration advances the generation and reports the new one. Every boss
// index entry written before the rotation is rebuilt by later audit passes.
func (s *WorldBossSpawnSchedule) RotateGeneration() uint64 {
	return 0
}

// RegisterBoss defines one world boss with its capacity, respawn cooldown and
// reward units. Empty identifiers, capacities and rewards outside the bounds
// and duplicate bosses are rejected.
func (s *WorldBossSpawnSchedule) RegisterBoss(spec BossSpec) (Boss, error) {
	return Boss{}, errNotImplemented
}

// ReviseBoss replaces the capacity, respawn cooldown and reward units of one
// boss, advances its version and leaves already opened spawn windows untouched.
func (s *WorldBossSpawnSchedule) ReviseBoss(bossID string, capacity int, respawnCycles uint64, rewardUnits int) (Boss, error) {
	return Boss{}, errNotImplemented
}

// Boss reports one defined boss.
func (s *WorldBossSpawnSchedule) Boss(bossID string) (Boss, bool) {
	if rec, ok := s.bosses[bossID]; ok {
		return rec.boss, true
	}
	return Boss{}, false
}

// Bosses reports every defined boss in definition order.
func (s *WorldBossSpawnSchedule) Bosses() []Boss {
	if len(s.bossIDs) == 0 {
		return nil
	}
	out := make([]Boss, 0, len(s.bossIDs))
	for _, bossID := range s.bossIDs {
		if rec, ok := s.bosses[bossID]; ok {
			out = append(out, rec.boss)
		}
	}
	return out
}

// BossCount reports how many bosses are defined.
func (s *WorldBossSpawnSchedule) BossCount() int {
	return len(s.bosses)
}

// Spawn opens one spawn window for a boss in one cycle. The boss must exist,
// the cycle must respect the respawn cooldown, the same boss and cycle may only
// be spawned once and both spawn limits must have room.
func (s *WorldBossSpawnSchedule) Spawn(bossID string, cycle uint64) (SpawnReport, error) {
	return SpawnReport{}, errNotImplemented
}

// SpawnRecord reports one spawn window.
func (s *WorldBossSpawnSchedule) SpawnRecord(spawnID string) (Spawn, bool) {
	if rec, ok := s.spawns[spawnID]; ok {
		return rec.spawn, true
	}
	return Spawn{}, false
}

// Spawns reports every spawn window in opening order.
func (s *WorldBossSpawnSchedule) Spawns() []Spawn {
	if len(s.spawnIDs) == 0 {
		return nil
	}
	out := make([]Spawn, 0, len(s.spawnIDs))
	for _, spawnID := range s.spawnIDs {
		if rec, ok := s.spawns[spawnID]; ok {
			out = append(out, rec.spawn)
		}
	}
	return out
}

// SpawnCount reports how many spawn windows are open or closed.
func (s *WorldBossSpawnSchedule) SpawnCount() int {
	return len(s.spawns)
}

// BossSpawns reports the first limit spawn windows of one boss in opening
// order. A non-positive limit reports no window.
func (s *WorldBossSpawnSchedule) BossSpawns(bossID string, limit int) []Spawn {
	if limit <= 0 {
		return nil
	}
	rec, ok := s.bosses[bossID]
	if !ok || len(rec.spawnIDs) == 0 {
		return nil
	}
	if limit > len(rec.spawnIDs) {
		limit = len(rec.spawnIDs)
	}
	out := make([]Spawn, 0, limit)
	for _, spawnID := range rec.spawnIDs[:limit] {
		if spawn, ok := s.spawns[spawnID]; ok {
			out = append(out, spawn.spawn)
		}
	}
	return out
}

// CloseSpawn closes one open spawn window. Closed and unknown windows are
// rejected.
func (s *WorldBossSpawnSchedule) CloseSpawn(spawnID string) (Spawn, error) {
	return Spawn{}, errNotImplemented
}

// Join registers one player in one open spawn window. The window must be open
// and not full, the player must be new to the window and the participation
// limit must have room.
func (s *WorldBossSpawnSchedule) Join(spawnID, playerID string) (JoinReport, error) {
	return JoinReport{}, errNotImplemented
}

// Participant reports one participation record.
func (s *WorldBossSpawnSchedule) Participant(spawnID, playerID string) (Participant, bool) {
	rec, ok := s.spawns[spawnID]
	if !ok {
		return Participant{}, false
	}
	if participant, ok := rec.players[playerID]; ok {
		return *participant, true
	}
	return Participant{}, false
}

// SpawnParticipants reports every participant of one spawn window in join
// order.
func (s *WorldBossSpawnSchedule) SpawnParticipants(spawnID string) []Participant {
	rec, ok := s.spawns[spawnID]
	if !ok || len(rec.playerIDs) == 0 {
		return nil
	}
	out := make([]Participant, 0, len(rec.playerIDs))
	for _, playerID := range rec.playerIDs {
		if participant, ok := rec.players[playerID]; ok {
			out = append(out, *participant)
		}
	}
	return out
}

// PlayerParticipations reports every spawn window one player joined in join
// order.
func (s *WorldBossSpawnSchedule) PlayerParticipations(playerID string) []Participant {
	entry, ok := s.players[playerID]
	if !ok || len(entry.spawnIDs) == 0 {
		return nil
	}
	out := make([]Participant, 0, len(entry.spawnIDs))
	for _, spawnID := range entry.spawnIDs {
		rec, ok := s.spawns[spawnID]
		if !ok {
			continue
		}
		if participant, ok := rec.players[playerID]; ok {
			out = append(out, *participant)
		}
	}
	return out
}

// PlayerJoinCount reports how many spawn windows one player joined.
func (s *WorldBossSpawnSchedule) PlayerJoinCount(playerID string) int {
	if entry, ok := s.players[playerID]; ok {
		return len(entry.spawnIDs)
	}
	return 0
}

// ParticipationCount reports how many players one spawn window holds.
func (s *WorldBossSpawnSchedule) ParticipationCount(spawnID string) int {
	if rec, ok := s.spawns[spawnID]; ok {
		return len(rec.playerIDs)
	}
	return 0
}

// BossSummary reports the boss aggregate.
func (s *WorldBossSpawnSchedule) BossSummary(bossID string) (BossSummary, bool) {
	rec, ok := s.bosses[bossID]
	if !ok {
		return BossSummary{}, false
	}
	summary := BossSummary{BossID: bossID, Spawns: len(rec.spawnIDs), Generation: s.generation}
	for _, spawnID := range rec.spawnIDs {
		spawn, ok := s.spawns[spawnID]
		if !ok {
			continue
		}
		switch spawn.spawn.Status {
		case SpawnOpen:
			summary.Open++
		case SpawnClosed:
			summary.Closed++
		}
		summary.Participants += len(spawn.playerIDs)
	}
	return summary, true
}

// Audit rebuilds the visible counters of the next boss index entries. One pass
// inspects at most AuditBudget boss entries, resumes where the previous pass
// stopped and never moves spawn windows or participation records.
func (s *WorldBossSpawnSchedule) Audit() (AuditReport, error) {
	return AuditReport{}, errNotImplemented
}

// LastAudit reports the outcome of the most recent audit pass.
func (s *WorldBossSpawnSchedule) LastAudit() AuditReport {
	return s.lastAudit
}

// Stats reports the counters of the schedule.
func (s *WorldBossSpawnSchedule) Stats() ScheduleStats {
	return s.stats
}

// Snapshot exports the schedule as opaque bytes.
func (s *WorldBossSpawnSchedule) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the whole schedule state with one snapshot atomically. The
// snapshot carries its own bounds.
func (s *WorldBossSpawnSchedule) Restore(data []byte) error {
	return errNotImplemented
}

// scheduleSnapshot is the serialized form written by Snapshot. It stays
// unexported so callers cannot address the internal boss or player indexes
// directly.
type scheduleSnapshot struct {
	Version      int
	Config       WorldBossConfig
	Generation   uint64
	Sequence     uint64
	Cursor       int
	Bosses       []Boss
	Spawns       []Spawn
	Participants []Participant
	LastAudit    AuditReport
	Stats        ScheduleStats
}

// validWorldBossConfig reports whether the bounds are usable.
func validWorldBossConfig(cfg WorldBossConfig) bool {
	return cfg.MaxBosses > 0 &&
		cfg.MaxSpawns > 0 &&
		cfg.MaxParticipants > 0 &&
		cfg.MaxCapacity > 0 &&
		cfg.MaxSpawnsPerBoss > 0 &&
		cfg.AuditBudget > 0
}

// marshalScheduleSnapshot encodes a snapshot.
func marshalScheduleSnapshot(snap scheduleSnapshot) ([]byte, error) {
	return json.Marshal(snap)
}
