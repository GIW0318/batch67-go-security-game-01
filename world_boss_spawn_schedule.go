package task

import (
	"encoding/json"
	"errors"
	"fmt"
	"sync"
)

var errNotImplemented = errors.New("not implemented")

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

const (
	SpawnOpen           = "open"
	SpawnClosed         = "closed"
	scheduleSnapshotVer = 1
)

type WorldBossConfig struct {
	MaxBosses        int
	MaxSpawns        int
	MaxParticipants  int
	MaxCapacity      int
	MaxSpawnsPerBoss int
	AuditBudget      int
}

type BossSpec struct {
	BossID        string
	Capacity      int
	RespawnCycles uint64
	RewardUnits   int
}

type Boss struct {
	BossID        string
	Capacity      int
	RespawnCycles uint64
	RewardUnits   int
	Version       uint64
	Sequence      uint64
	Generation    uint64
}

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

type SpawnReport struct {
	SpawnID    string
	BossID     string
	Cycle      uint64
	Capacity   int
	Joined     int
	Status     string
	BossSpawns int
	Generation uint64
}

type Participant struct {
	SpawnID    string
	BossID     string
	PlayerID   string
	Sequence   uint64
	Generation uint64
}

type JoinReport struct {
	SpawnID     string
	BossID      string
	PlayerID    string
	Joined      int
	Capacity    int
	Status      string
	PlayerJoins int
	Generation  uint64
}

type BossSummary struct {
	BossID       string
	Spawns       int
	Open         int
	Closed       int
	Participants int
	Generation   uint64
}

type AuditReport struct {
	Examined   int
	Repaired   int
	Retained   int
	BudgetLeft int
	Generation uint64
}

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

type bossCycleKey struct {
	bossID string
	cycle  uint64
}

type participationKey struct {
	spawnID  string
	playerID string
}

type bossRecord struct {
	boss             Boss
	spawnIndices     []int
	lastCycle        uint64
	gen              uint64
	openCount        int
	closedCount      int
	participantCount int
}

type WorldBossSpawnSchedule struct {
	cfg WorldBossConfig

	mu         sync.RWMutex
	generation uint64
	sequence   uint64
	cursor     int

	bosses             []bossRecord
	bossByID           map[string]int
	spawns             []Spawn
	spawnByID          map[string]int
	joinIndices        [][]int
	participants       []Participant
	participationByKey map[participationKey]int
	playerJoins        map[string][]int
	cycleByBoss        map[bossCycleKey]int

	lastAudit AuditReport
	stats     ScheduleStats
}

func NewWorldBossSpawnSchedule(cfg WorldBossConfig) *WorldBossSpawnSchedule {
	return &WorldBossSpawnSchedule{
		cfg:                cfg,
		generation:         1,
		bossByID:           make(map[string]int),
		spawnByID:          make(map[string]int),
		joinIndices:        make([][]int, 0),
		participationByKey: make(map[participationKey]int),
		playerJoins:        make(map[string][]int),
		cycleByBoss:        make(map[bossCycleKey]int),
		stats:              ScheduleStats{Generation: 1},
	}
}

func (s *WorldBossSpawnSchedule) rejectLocked(err error) error {
	s.stats.Rejected++
	return err
}

func (s *WorldBossSpawnSchedule) nextSequenceLocked() uint64 {
	s.sequence++
	return s.sequence
}

func (s *WorldBossSpawnSchedule) Config() WorldBossConfig {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.cfg
}

func (s *WorldBossSpawnSchedule) Configure(cfg WorldBossConfig) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !validWorldBossConfig(cfg) {
		return s.rejectLocked(ErrInvalidArgument)
	}
	s.cfg = cfg
	s.generation++
	s.stats.Generation = s.generation
	return nil
}

func (s *WorldBossSpawnSchedule) Generation() uint64 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.generation
}

func (s *WorldBossSpawnSchedule) RotateGeneration() uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.generation++
	s.stats.Generation = s.generation
	s.stats.Rotations++
	return s.generation
}

func (s *WorldBossSpawnSchedule) RegisterBoss(spec BossSpec) (Boss, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if !validBossSpec(spec, s.cfg) {
		return Boss{}, s.rejectLocked(ErrInvalidArgument)
	}
	if _, exists := s.bossByID[spec.BossID]; exists {
		return Boss{}, s.rejectLocked(ErrBossExists)
	}
	if len(s.bosses) >= s.cfg.MaxBosses {
		return Boss{}, s.rejectLocked(ErrBossLimit)
	}

	sequence := s.nextSequenceLocked()
	boss := Boss{
		BossID:        spec.BossID,
		Capacity:      spec.Capacity,
		RespawnCycles: spec.RespawnCycles,
		RewardUnits:   spec.RewardUnits,
		Version:       1,
		Sequence:      sequence,
		Generation:    s.generation,
	}

	bossIndex := len(s.bosses)
	s.bosses = append(s.bosses, bossRecord{boss: boss, gen: s.generation})
	s.bossByID[spec.BossID] = bossIndex
	s.stats.Bosses++
	s.stats.Registered++
	s.stats.Generation = s.generation
	return boss, nil
}

func (s *WorldBossSpawnSchedule) ReviseBoss(bossID string, capacity int, respawnCycles uint64, rewardUnits int) (Boss, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if bossID == "" || capacity <= 0 || capacity > s.cfg.MaxCapacity ||
		respawnCycles == 0 || rewardUnits <= 0 {
		return Boss{}, s.rejectLocked(ErrInvalidArgument)
	}
	bossIndex, ok := s.bossByID[bossID]
	if !ok {
		return Boss{}, s.rejectLocked(ErrBossMissing)
	}

	record := &s.bosses[bossIndex]
	sequence := s.nextSequenceLocked()
	record.boss.Capacity = capacity
	record.boss.RespawnCycles = respawnCycles
	record.boss.RewardUnits = rewardUnits
	record.boss.Version++
	record.boss.Sequence = sequence
	record.boss.Generation = s.generation
	record.gen = s.generation
	s.stats.Revised++
	s.stats.Generation = s.generation
	return record.boss, nil
}

func (s *WorldBossSpawnSchedule) Boss(bossID string) (Boss, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	bossIndex, ok := s.bossByID[bossID]
	if !ok {
		return Boss{}, false
	}
	return s.bosses[bossIndex].boss, true
}

func (s *WorldBossSpawnSchedule) Bosses() []Boss {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if len(s.bosses) == 0 {
		return nil
	}
	out := make([]Boss, 0, len(s.bosses))
	for i := range s.bosses {
		out = append(out, s.bosses[i].boss)
	}
	return out
}

func (s *WorldBossSpawnSchedule) BossCount() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.bosses)
}

func (s *WorldBossSpawnSchedule) Spawn(bossID string, cycle uint64) (SpawnReport, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if bossID == "" || cycle == 0 {
		return SpawnReport{}, s.rejectLocked(ErrInvalidArgument)
	}
	bossIndex, ok := s.bossByID[bossID]
	if !ok {
		return SpawnReport{}, s.rejectLocked(ErrBossMissing)
	}
	record := &s.bosses[bossIndex]

	if len(s.spawns) >= s.cfg.MaxSpawns || len(record.spawnIndices) >= s.cfg.MaxSpawnsPerBoss {
		return SpawnReport{}, s.rejectLocked(ErrSpawnLimit)
	}

	cycleKey := bossCycleKey{bossID: bossID, cycle: cycle}
	if _, exists := s.cycleByBoss[cycleKey]; exists {
		return SpawnReport{}, s.rejectLocked(ErrSpawnExists)
	}
	if len(record.spawnIndices) > 0 &&
		(cycle < record.lastCycle || cycle-record.lastCycle < record.boss.RespawnCycles) {
		return SpawnReport{}, s.rejectLocked(ErrSpawnCooldown)
	}

	sequence := s.nextSequenceLocked()
	spawnID := fmt.Sprintf("spawn-%d", sequence)
	spawn := Spawn{
		SpawnID:    spawnID,
		BossID:     record.boss.BossID,
		Cycle:      cycle,
		Capacity:   record.boss.Capacity,
		Status:     SpawnOpen,
		Sequence:   sequence,
		Generation: s.generation,
	}

	spawnIndex := len(s.spawns)
	s.spawns = append(s.spawns, spawn)
	s.spawnByID[spawnID] = spawnIndex
	s.joinIndices = append(s.joinIndices, nil)
	record.spawnIndices = append(record.spawnIndices, spawnIndex)
	record.lastCycle = cycle
	record.openCount++
	record.gen = s.generation
	s.cycleByBoss[cycleKey] = spawnIndex

	s.stats.Spawns++
	s.stats.Open++
	s.stats.Spawned++
	s.stats.Generation = s.generation

	return SpawnReport{
		SpawnID:    spawnID,
		BossID:     spawn.BossID,
		Cycle:      cycle,
		Capacity:   spawn.Capacity,
		Status:     SpawnOpen,
		BossSpawns: len(record.spawnIndices),
		Generation: s.generation,
	}, nil
}

func (s *WorldBossSpawnSchedule) SpawnRecord(spawnID string) (Spawn, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	spawnIndex, ok := s.spawnByID[spawnID]
	if !ok {
		return Spawn{}, false
	}
	return s.spawns[spawnIndex], true
}

func (s *WorldBossSpawnSchedule) Spawns() []Spawn {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if len(s.spawns) == 0 {
		return nil
	}
	out := make([]Spawn, len(s.spawns))
	copy(out, s.spawns)
	return out
}

func (s *WorldBossSpawnSchedule) SpawnCount() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.spawns)
}

func (s *WorldBossSpawnSchedule) BossSpawns(bossID string, limit int) []Spawn {
	if limit <= 0 {
		return nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()

	bossIndex, ok := s.bossByID[bossID]
	if !ok {
		return nil
	}
	record := &s.bosses[bossIndex]
	if len(record.spawnIndices) == 0 {
		return nil
	}
	available := limit
	if available > len(record.spawnIndices) {
		available = len(record.spawnIndices)
	}
	out := make([]Spawn, 0, available)
	for _, spawnIndex := range record.spawnIndices[:available] {
		out = append(out, s.spawns[spawnIndex])
	}
	return out
}

func (s *WorldBossSpawnSchedule) CloseSpawn(spawnID string) (Spawn, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if spawnID == "" {
		return Spawn{}, s.rejectLocked(ErrInvalidArgument)
	}
	spawnIndex, ok := s.spawnByID[spawnID]
	if !ok {
		return Spawn{}, s.rejectLocked(ErrSpawnMissing)
	}
	spawn := &s.spawns[spawnIndex]
	if spawn.Status != SpawnOpen {
		return Spawn{}, s.rejectLocked(ErrSpawnState)
	}

	sequence := s.nextSequenceLocked()
	spawn.Status = SpawnClosed
	spawn.Sequence = sequence
	spawn.Generation = s.generation

	record := &s.bosses[s.bossByID[spawn.BossID]]
	record.openCount--
	record.closedCount++
	record.gen = s.generation
	s.stats.Open--
	s.stats.Closed++
	s.stats.Closures++
	s.stats.Generation = s.generation
	return *spawn, nil
}

func (s *WorldBossSpawnSchedule) Join(spawnID, playerID string) (JoinReport, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if spawnID == "" || playerID == "" {
		return JoinReport{}, s.rejectLocked(ErrInvalidArgument)
	}
	spawnIndex, ok := s.spawnByID[spawnID]
	if !ok {
		return JoinReport{}, s.rejectLocked(ErrSpawnMissing)
	}
	spawn := &s.spawns[spawnIndex]
	if spawn.Status != SpawnOpen {
		return JoinReport{}, s.rejectLocked(ErrSpawnState)
	}
	if spawn.Joined >= spawn.Capacity {
		return JoinReport{}, s.rejectLocked(ErrSpawnFull)
	}
	key := participationKey{spawnID: spawn.SpawnID, playerID: playerID}
	if _, exists := s.participationByKey[key]; exists {
		return JoinReport{}, s.rejectLocked(ErrParticipantExists)
	}
	if len(s.participants) >= s.cfg.MaxParticipants {
		return JoinReport{}, s.rejectLocked(ErrParticipantLimit)
	}

	sequence := s.nextSequenceLocked()
	participant := Participant{
		SpawnID:    spawn.SpawnID,
		BossID:     spawn.BossID,
		PlayerID:   playerID,
		Sequence:   sequence,
		Generation: s.generation,
	}
	participantIndex := len(s.participants)
	s.participants = append(s.participants, participant)
	s.participationByKey[key] = participantIndex
	s.joinIndices[spawnIndex] = append(s.joinIndices[spawnIndex], participantIndex)
	spawn.Joined++
	spawn.Generation = s.generation

	playerJoins := append(s.playerJoins[playerID], participantIndex)
	s.playerJoins[playerID] = playerJoins

	record := &s.bosses[s.bossByID[spawn.BossID]]
	record.participantCount++
	record.gen = s.generation
	s.stats.Participants++
	s.stats.Joins++
	s.stats.Generation = s.generation

	return JoinReport{
		SpawnID:     spawn.SpawnID,
		BossID:      spawn.BossID,
		PlayerID:    playerID,
		Joined:      spawn.Joined,
		Capacity:    spawn.Capacity,
		Status:      SpawnOpen,
		PlayerJoins: len(playerJoins),
		Generation:  s.generation,
	}, nil
}

func (s *WorldBossSpawnSchedule) Participant(spawnID, playerID string) (Participant, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	participantIndex, ok := s.participationByKey[participationKey{spawnID: spawnID, playerID: playerID}]
	if !ok {
		return Participant{}, false
	}
	return s.participants[participantIndex], true
}

func (s *WorldBossSpawnSchedule) SpawnParticipants(spawnID string) []Participant {
	s.mu.RLock()
	defer s.mu.RUnlock()
	spawnIndex, ok := s.spawnByID[spawnID]
	if !ok {
		return nil
	}
	indices := s.joinIndices[spawnIndex]
	if len(indices) == 0 {
		return nil
	}
	out := make([]Participant, 0, len(indices))
	for _, participantIndex := range indices {
		out = append(out, s.participants[participantIndex])
	}
	return out
}

func (s *WorldBossSpawnSchedule) PlayerParticipations(playerID string) []Participant {
	s.mu.RLock()
	defer s.mu.RUnlock()
	indices, ok := s.playerJoins[playerID]
	if !ok || len(indices) == 0 {
		return nil
	}
	out := make([]Participant, 0, len(indices))
	for _, participantIndex := range indices {
		out = append(out, s.participants[participantIndex])
	}
	return out
}

func (s *WorldBossSpawnSchedule) PlayerJoinCount(playerID string) int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.playerJoins[playerID])
}

func (s *WorldBossSpawnSchedule) ParticipationCount(spawnID string) int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	spawnIndex, ok := s.spawnByID[spawnID]
	if !ok {
		return 0
	}
	return len(s.joinIndices[spawnIndex])
}

func (s *WorldBossSpawnSchedule) BossSummary(bossID string) (BossSummary, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	bossIndex, ok := s.bossByID[bossID]
	if !ok {
		return BossSummary{}, false
	}
	record := &s.bosses[bossIndex]
	return BossSummary{
		BossID:       bossID,
		Spawns:       len(record.spawnIndices),
		Open:         record.openCount,
		Closed:       record.closedCount,
		Participants: record.participantCount,
		Generation:   s.generation,
	}, true
}

func (s *WorldBossSpawnSchedule) rebuildBossCountsLocked(record *bossRecord) (open int, closed int, participants int) {
	for _, spawnIndex := range record.spawnIndices {
		spawn := &s.spawns[spawnIndex]
		joined := len(s.joinIndices[spawnIndex])
		if spawn.Joined != joined {
			spawn.Joined = joined
		}
		switch spawn.Status {
		case SpawnOpen:
			open++
		case SpawnClosed:
			closed++
		}
		participants += joined
	}
	return open, closed, participants
}

func (s *WorldBossSpawnSchedule) Audit() (AuditReport, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	budget := s.cfg.AuditBudget
	if budget <= 0 {
		return AuditReport{}, s.rejectLocked(ErrInvalidArgument)
	}
	report := AuditReport{BudgetLeft: budget, Generation: s.generation}
	if s.cursor < 0 || s.cursor > len(s.bosses) {
		s.cursor = 0
	}

	end := s.cursor + budget
	if end > len(s.bosses) {
		end = len(s.bosses)
	}
	for i := s.cursor; i < end; i++ {
		record := &s.bosses[i]
		open, closed, participants := s.rebuildBossCountsLocked(record)
		stale := record.gen != s.generation
		mismatch := record.openCount != open || record.closedCount != closed || record.participantCount != participants
		if stale || mismatch {
			record.openCount = open
			record.closedCount = closed
			record.participantCount = participants
			record.gen = s.generation
			report.Repaired++
		} else {
			report.Retained++
		}
		report.Examined++
	}

	s.cursor = end
	if s.cursor >= len(s.bosses) {
		s.cursor = 0
	}
	report.BudgetLeft = budget - report.Examined
	s.stats.Repaired += int64(report.Repaired)
	s.lastAudit = report
	return report, nil
}

func (s *WorldBossSpawnSchedule) LastAudit() AuditReport {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.lastAudit
}

func (s *WorldBossSpawnSchedule) Stats() ScheduleStats {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.stats
}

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

func (s *WorldBossSpawnSchedule) Snapshot() ([]byte, error) {
	s.mu.RLock()
	bosses := make([]Boss, len(s.bosses))
	for i := range s.bosses {
		bosses[i] = s.bosses[i].boss
	}
	snapshot := scheduleSnapshot{
		Version:      scheduleSnapshotVer,
		Config:       s.cfg,
		Generation:   s.generation,
		Sequence:     s.sequence,
		Cursor:       s.cursor,
		Bosses:       bosses,
		Spawns:       s.spawns,
		Participants: s.participants,
		LastAudit:    s.lastAudit,
		Stats:        s.stats,
	}
	data, err := marshalScheduleSnapshot(snapshot)
	s.mu.RUnlock()
	return data, err
}

func (s *WorldBossSpawnSchedule) Restore(data []byte) error {
	var snapshot scheduleSnapshot
	if err := json.Unmarshal(data, &snapshot); err != nil {
		s.countRejectedRestore()
		return ErrBadSnapshot
	}
	next, err := rebuildScheduleSnapshot(&snapshot)
	if err != nil {
		s.countRejectedRestore()
		return ErrBadSnapshot
	}

	s.mu.Lock()
	s.cfg = next.cfg
	s.generation = next.generation
	s.sequence = next.sequence
	s.cursor = next.cursor
	s.bosses = next.bosses
	s.bossByID = next.bossByID
	s.spawns = next.spawns
	s.spawnByID = next.spawnByID
	s.joinIndices = next.joinIndices
	s.participants = next.participants
	s.participationByKey = next.participationByKey
	s.playerJoins = next.playerJoins
	s.cycleByBoss = next.cycleByBoss
	s.lastAudit = next.lastAudit
	s.stats = next.stats
	s.mu.Unlock()
	return nil
}

func (s *WorldBossSpawnSchedule) countRejectedRestore() {
	s.mu.Lock()
	s.stats.Rejected++
	s.mu.Unlock()
}

func validWorldBossConfig(cfg WorldBossConfig) bool {
	return cfg.MaxBosses > 0 && cfg.MaxSpawns > 0 && cfg.MaxParticipants > 0 &&
		cfg.MaxCapacity > 0 && cfg.MaxSpawnsPerBoss > 0 && cfg.AuditBudget > 0
}

func validBossSpec(spec BossSpec, cfg WorldBossConfig) bool {
	return spec.BossID != "" && spec.Capacity > 0 && spec.Capacity <= cfg.MaxCapacity &&
		spec.RespawnCycles > 0 && spec.RewardUnits > 0
}

func marshalScheduleSnapshot(snapshot scheduleSnapshot) ([]byte, error) {
	return json.Marshal(snapshot)
}

func rebuildScheduleSnapshot(snapshot *scheduleSnapshot) (*WorldBossSpawnSchedule, error) {
	if snapshot.Version != scheduleSnapshotVer || !validWorldBossConfig(snapshot.Config) || snapshot.Generation == 0 {
		return nil, ErrBadSnapshot
	}

	next := NewWorldBossSpawnSchedule(snapshot.Config)
	next.generation = snapshot.Generation
	next.sequence = snapshot.Sequence
	next.cursor = snapshot.Cursor
	if next.cursor < 0 || next.cursor > len(snapshot.Bosses) {
		next.cursor = 0
	}
	next.lastAudit = snapshot.LastAudit
	next.stats = snapshot.Stats
	next.stats.Generation = snapshot.Generation

	for _, boss := range snapshot.Bosses {
		if boss.BossID == "" || boss.Capacity <= 0 || boss.RespawnCycles == 0 ||
			boss.RewardUnits <= 0 || boss.Version == 0 || boss.Sequence == 0 || boss.Generation == 0 {
			return nil, ErrBadSnapshot
		}
		if _, exists := next.bossByID[boss.BossID]; exists {
			return nil, ErrBadSnapshot
		}
		bossIndex := len(next.bosses)
		next.bosses = append(next.bosses, bossRecord{boss: boss, gen: snapshot.Generation})
		next.bossByID[boss.BossID] = bossIndex
	}

	for _, spawn := range snapshot.Spawns {
		if spawn.SpawnID == "" || spawn.BossID == "" || spawn.Cycle == 0 ||
			spawn.Capacity <= 0 || spawn.Sequence == 0 || spawn.Generation == 0 ||
			(spawn.Status != SpawnOpen && spawn.Status != SpawnClosed) ||
			spawn.Joined < 0 || spawn.Joined > spawn.Capacity {
			return nil, ErrBadSnapshot
		}
		bossIndex, ok := next.bossByID[spawn.BossID]
		if !ok {
			return nil, ErrBadSnapshot
		}
		if _, exists := next.spawnByID[spawn.SpawnID]; exists {
			return nil, ErrBadSnapshot
		}
		cycleKey := bossCycleKey{bossID: spawn.BossID, cycle: spawn.Cycle}
		if _, exists := next.cycleByBoss[cycleKey]; exists {
			return nil, ErrBadSnapshot
		}

		spawnIndex := len(next.spawns)
		next.spawns = append(next.spawns, spawn)
		next.spawnByID[spawn.SpawnID] = spawnIndex
		next.joinIndices = append(next.joinIndices, nil)
		next.cycleByBoss[cycleKey] = spawnIndex

		record := &next.bosses[bossIndex]
		record.spawnIndices = append(record.spawnIndices, spawnIndex)
		if spawn.Cycle > record.lastCycle {
			record.lastCycle = spawn.Cycle
		}
	}

	for _, participant := range snapshot.Participants {
		if participant.SpawnID == "" || participant.BossID == "" || participant.PlayerID == "" ||
			participant.Sequence == 0 || participant.Generation == 0 {
			return nil, ErrBadSnapshot
		}
		spawnIndex, ok := next.spawnByID[participant.SpawnID]
		if !ok {
			return nil, ErrBadSnapshot
		}
		if next.spawns[spawnIndex].BossID != participant.BossID {
			return nil, ErrBadSnapshot
		}
		key := participationKey{spawnID: participant.SpawnID, playerID: participant.PlayerID}
		if _, exists := next.participationByKey[key]; exists {
			return nil, ErrBadSnapshot
		}
		participantIndex := len(next.participants)
		next.participants = append(next.participants, participant)
		next.participationByKey[key] = participantIndex
		next.joinIndices[spawnIndex] = append(next.joinIndices[spawnIndex], participantIndex)
		next.playerJoins[participant.PlayerID] = append(next.playerJoins[participant.PlayerID], participantIndex)
	}

	openCount := 0
	closedCount := 0
	for spawnIndex := range next.spawns {
		joined := len(next.joinIndices[spawnIndex])
		if next.spawns[spawnIndex].Joined != joined || joined > next.spawns[spawnIndex].Capacity {
			return nil, ErrBadSnapshot
		}
		switch next.spawns[spawnIndex].Status {
		case SpawnOpen:
			openCount++
		case SpawnClosed:
			closedCount++
		}
	}

	for bossIndex := range next.bosses {
		record := &next.bosses[bossIndex]
		open, closed, participants := next.rebuildBossCountsLocked(record)
		record.openCount = open
		record.closedCount = closed
		record.participantCount = participants
	}
	next.stats.Bosses = len(next.bosses)
	next.stats.Spawns = len(next.spawns)
	next.stats.Open = openCount
	next.stats.Closed = closedCount
	next.stats.Participants = len(next.participants)
	return next, nil
}
