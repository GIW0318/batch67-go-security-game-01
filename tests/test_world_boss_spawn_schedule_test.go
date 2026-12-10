package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-game-world-boss-spawn-schedule"
)

func testWorldBossConfig() impl.WorldBossConfig {
	return impl.WorldBossConfig{
		MaxBosses:        64,
		MaxSpawns:        64,
		MaxParticipants:  100,
		MaxCapacity:      8,
		MaxSpawnsPerBoss: 8,
		AuditBudget:      4,
	}
}

func newWorldBossSchedule(t *testing.T) *impl.WorldBossSpawnSchedule {
	t.Helper()
	return impl.NewWorldBossSpawnSchedule(testWorldBossConfig())
}

func registerBoss(t *testing.T, schedule *impl.WorldBossSpawnSchedule, spec impl.BossSpec) impl.Boss {
	t.Helper()
	boss, err := schedule.RegisterBoss(spec)
	if err != nil {
		t.Fatalf("RegisterBoss(%s): %v", spec.BossID, err)
	}
	return boss
}

func spawnBoss(t *testing.T, schedule *impl.WorldBossSpawnSchedule, bossID string, cycle uint64) impl.SpawnReport {
	t.Helper()
	report, err := schedule.Spawn(bossID, cycle)
	if err != nil {
		t.Fatalf("Spawn(%s, %d): %v", bossID, cycle, err)
	}
	return report
}

func joinSpawn(t *testing.T, schedule *impl.WorldBossSpawnSchedule, spawnID, playerID string) impl.JoinReport {
	t.Helper()
	report, err := schedule.Join(spawnID, playerID)
	if err != nil {
		t.Fatalf("Join(%s, %s): %v", spawnID, playerID, err)
	}
	return report
}

func closeSpawn(t *testing.T, schedule *impl.WorldBossSpawnSchedule, spawnID string) impl.Spawn {
	t.Helper()
	spawn, err := schedule.CloseSpawn(spawnID)
	if err != nil {
		t.Fatalf("CloseSpawn(%s): %v", spawnID, err)
	}
	return spawn
}

func TestNewWorldBossScheduleReportsEmptyState(t *testing.T) {
	schedule := newWorldBossSchedule(t)
	if got := schedule.Config(); got != testWorldBossConfig() {
		t.Fatalf("Config() = %+v, want %+v", got, testWorldBossConfig())
	}
	if got := schedule.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1 for an empty schedule", got)
	}
	if got := schedule.BossCount(); got != 0 {
		t.Fatalf("BossCount() = %d, want 0", got)
	}
	if got := schedule.Bosses(); len(got) != 0 {
		t.Fatalf("Bosses() = %+v, want no boss", got)
	}
	if _, ok := schedule.Boss("b1"); ok {
		t.Fatal("Boss(b1) reported a boss that was never defined")
	}
	if got := schedule.SpawnCount(); got != 0 {
		t.Fatalf("SpawnCount() = %d, want 0", got)
	}
	if got := schedule.Spawns(); len(got) != 0 {
		t.Fatalf("Spawns() = %+v, want no spawn window", got)
	}
	if _, ok := schedule.SpawnRecord("s1"); ok {
		t.Fatal("SpawnRecord(s1) reported a window that was never opened")
	}
	if got := schedule.BossSpawns("b1", 5); len(got) != 0 {
		t.Fatalf("BossSpawns(b1, 5) = %+v, want no window", got)
	}
	if _, ok := schedule.Participant("s1", "p1"); ok {
		t.Fatal("Participant(s1, p1) reported a participation that was never made")
	}
	if got := schedule.SpawnParticipants("s1"); len(got) != 0 {
		t.Fatalf("SpawnParticipants(s1) = %+v, want no participant", got)
	}
	if got := schedule.PlayerParticipations("p1"); len(got) != 0 {
		t.Fatalf("PlayerParticipations(p1) = %+v, want no participation", got)
	}
	if got := schedule.PlayerJoinCount("p1"); got != 0 {
		t.Fatalf("PlayerJoinCount(p1) = %d, want 0", got)
	}
	if got := schedule.ParticipationCount("s1"); got != 0 {
		t.Fatalf("ParticipationCount(s1) = %d, want 0", got)
	}
	if _, ok := schedule.BossSummary("b1"); ok {
		t.Fatal("BossSummary(b1) reported a boss without spawn windows")
	}
	if got := schedule.LastAudit(); got != (impl.AuditReport{}) {
		t.Fatalf("LastAudit() = %+v, want a zero report", got)
	}
	stats := schedule.Stats()
	if stats.Bosses != 0 || stats.Spawns != 0 || stats.Open != 0 || stats.Closed != 0 {
		t.Fatalf("Stats() = %+v, want an empty schedule", stats)
	}
	if stats.Participants != 0 || stats.Registered != 0 || stats.Spawned != 0 || stats.Joins != 0 {
		t.Fatalf("Stats() = %+v, want zero counters", stats)
	}
	if stats.Generation != 1 {
		t.Fatalf("Stats().Generation = %d, want 1", stats.Generation)
	}
	boss := registerBoss(t, schedule, impl.BossSpec{
		BossID: "b1", Capacity: 3, RespawnCycles: 2, RewardUnits: 50,
	})
	wantBoss := impl.Boss{
		BossID: "b1", Capacity: 3, RespawnCycles: 2, RewardUnits: 50,
		Version: 1, Sequence: 1, Generation: 1,
	}
	if boss != wantBoss {
		t.Fatalf("RegisterBoss(b1) = %+v, want %+v", boss, wantBoss)
	}
	if got := schedule.BossCount(); got != 1 {
		t.Fatalf("BossCount() = %d, want 1", got)
	}
	if got := schedule.Bosses(); len(got) != 1 || got[0] != wantBoss {
		t.Fatalf("Bosses() = %+v, want the defined boss", got)
	}
	summary, ok := schedule.BossSummary("b1")
	if !ok {
		t.Fatal("BossSummary(b1) did not report the defined boss")
	}
	wantSummary := impl.BossSummary{BossID: "b1", Generation: 1}
	if summary != wantSummary {
		t.Fatalf("BossSummary(b1) = %+v, want %+v", summary, wantSummary)
	}
}

func TestConfigureScheduleBoundsTakeEffect(t *testing.T) {
	schedule := newWorldBossSchedule(t)
	tight := testWorldBossConfig()
	tight.MaxBosses = 2
	tight.MaxSpawns = 2
	tight.MaxParticipants = 2
	tight.MaxCapacity = 2
	tight.MaxSpawnsPerBoss = 1
	tight.AuditBudget = 1
	if err := schedule.Configure(tight); err != nil {
		t.Fatalf("Configure(tight): %v", err)
	}
	if got := schedule.Config(); got != tight {
		t.Fatalf("Config() = %+v, want %+v", got, tight)
	}
	if got := schedule.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after reconfiguration", got)
	}
	registerBoss(t, schedule, impl.BossSpec{BossID: "b1", Capacity: 2, RespawnCycles: 1, RewardUnits: 10})
	registerBoss(t, schedule, impl.BossSpec{BossID: "b2", Capacity: 2, RespawnCycles: 1, RewardUnits: 10})
	if _, err := schedule.RegisterBoss(impl.BossSpec{
		BossID: "b3", Capacity: 2, RespawnCycles: 1, RewardUnits: 10,
	}); !errors.Is(err, impl.ErrBossLimit) {
		t.Fatalf("RegisterBoss past the boss limit = %v, want ErrBossLimit", err)
	}
	first := spawnBoss(t, schedule, "b1", 1)
	if first.BossSpawns != 1 || first.Generation != 2 {
		t.Fatalf("Spawn(b1, 1) = %+v, want the first window at generation 2", first)
	}
	if _, err := schedule.Spawn("b1", 2); !errors.Is(err, impl.ErrSpawnLimit) {
		t.Fatalf("Spawn past the per-boss limit = %v, want ErrSpawnLimit", err)
	}
	second := spawnBoss(t, schedule, "b2", 1)
	if second.BossSpawns != 1 {
		t.Fatalf("Spawn(b2, 1) = %+v, want one boss window", second)
	}
	if _, err := schedule.Spawn("b2", 2); !errors.Is(err, impl.ErrSpawnLimit) {
		t.Fatalf("Spawn past the global limit = %v, want ErrSpawnLimit", err)
	}
	joinSpawn(t, schedule, first.SpawnID, "p1")
	joinSpawn(t, schedule, first.SpawnID, "p2")
	if _, err := schedule.Join(first.SpawnID, "p3"); !errors.Is(err, impl.ErrSpawnFull) {
		t.Fatalf("Join a full window = %v, want ErrSpawnFull", err)
	}
	stats := schedule.Stats()
	if stats.Registered != 2 || stats.Spawned != 2 || stats.Joins != 2 || stats.Rejected != 4 {
		t.Fatalf("Stats() = %+v, want two bosses, two windows, two joins and four rejections", stats)
	}
	if stats.Bosses != 2 || stats.Spawns != 2 || stats.Open != 2 || stats.Participants != 2 {
		t.Fatalf("Stats() = %+v, want two open windows with two participants", stats)
	}
	wide := testWorldBossConfig()
	if err := schedule.Configure(wide); err != nil {
		t.Fatalf("Configure(wide): %v", err)
	}
	if got := schedule.Generation(); got != 3 {
		t.Fatalf("Generation() = %d, want 3 after the second reconfiguration", got)
	}
	continued := spawnBoss(t, schedule, "b1", 2)
	if continued.BossSpawns != 2 || continued.Generation != 3 {
		t.Fatalf("Spawn(b1, 2) = %+v, want the second boss window at generation 3", continued)
	}
	if got := schedule.Stats().Spawned; got != 3 {
		t.Fatalf("Stats().Spawned = %d, want 3", got)
	}
}

func TestConfigureScheduleRejectsInvalidBounds(t *testing.T) {
	schedule := newWorldBossSchedule(t)
	base := schedule.Config()
	invalid := []impl.WorldBossConfig{
		{MaxBosses: 0, MaxSpawns: 64, MaxParticipants: 100, MaxCapacity: 8, MaxSpawnsPerBoss: 8, AuditBudget: 4},
		{MaxBosses: 64, MaxSpawns: 0, MaxParticipants: 100, MaxCapacity: 8, MaxSpawnsPerBoss: 8, AuditBudget: 4},
		{MaxBosses: 64, MaxSpawns: 64, MaxParticipants: 0, MaxCapacity: 8, MaxSpawnsPerBoss: 8, AuditBudget: 4},
		{MaxBosses: 64, MaxSpawns: 64, MaxParticipants: 100, MaxCapacity: 0, MaxSpawnsPerBoss: 8, AuditBudget: 4},
		{MaxBosses: 64, MaxSpawns: 64, MaxParticipants: 100, MaxCapacity: 8, MaxSpawnsPerBoss: 0, AuditBudget: 4},
		{MaxBosses: 64, MaxSpawns: 64, MaxParticipants: 100, MaxCapacity: 8, MaxSpawnsPerBoss: 8, AuditBudget: 0},
	}
	for i, cfg := range invalid {
		if err := schedule.Configure(cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(invalid %d) = %v, want ErrInvalidArgument", i, err)
		}
		if got := schedule.Config(); got != base {
			t.Fatalf("Config() after invalid %d = %+v, want the original bounds", i, got)
		}
	}
	if got := schedule.Generation(); got != 1 {
		t.Fatalf("Generation() after rejected bounds = %d, want 1", got)
	}
	if got := schedule.Stats().Generation; got != 1 {
		t.Fatalf("Stats().Generation after rejected bounds = %d, want 1", got)
	}
}

func TestRegisterBossDefinesSpawnLimits(t *testing.T) {
	schedule := newWorldBossSchedule(t)
	boss := registerBoss(t, schedule, impl.BossSpec{
		BossID: "b1", Capacity: 3, RespawnCycles: 2, RewardUnits: 50,
	})
	wantBoss := impl.Boss{
		BossID: "b1", Capacity: 3, RespawnCycles: 2, RewardUnits: 50,
		Version: 1, Sequence: 1, Generation: 1,
	}
	if boss != wantBoss {
		t.Fatalf("RegisterBoss(b1) = %+v, want %+v", boss, wantBoss)
	}
	if _, err := schedule.RegisterBoss(impl.BossSpec{
		BossID: "b1", Capacity: 3, RespawnCycles: 2, RewardUnits: 50,
	}); !errors.Is(err, impl.ErrBossExists) {
		t.Fatalf("duplicate RegisterBoss(b1) = %v, want ErrBossExists", err)
	}
	invalid := []impl.BossSpec{
		{BossID: "", Capacity: 3, RespawnCycles: 2, RewardUnits: 50},
		{BossID: "b2", Capacity: 0, RespawnCycles: 2, RewardUnits: 50},
		{BossID: "b3", Capacity: 9, RespawnCycles: 2, RewardUnits: 50},
		{BossID: "b4", Capacity: 3, RespawnCycles: 0, RewardUnits: 50},
		{BossID: "b5", Capacity: 3, RespawnCycles: 2, RewardUnits: 0},
		{BossID: "b6", Capacity: 3, RespawnCycles: 2, RewardUnits: -5},
	}
	for i, spec := range invalid {
		if _, err := schedule.RegisterBoss(spec); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("RegisterBoss(invalid %d) = %v, want ErrInvalidArgument", i, err)
		}
	}
	revised, err := schedule.ReviseBoss("b1", 4, 3, 60)
	if err != nil {
		t.Fatalf("ReviseBoss(b1): %v", err)
	}
	wantRevised := impl.Boss{
		BossID: "b1", Capacity: 4, RespawnCycles: 3, RewardUnits: 60,
		Version: 2, Sequence: 2, Generation: 1,
	}
	if revised != wantRevised {
		t.Fatalf("ReviseBoss(b1) = %+v, want %+v", revised, wantRevised)
	}
	if _, err := schedule.ReviseBoss("ghost", 4, 3, 60); !errors.Is(err, impl.ErrBossMissing) {
		t.Fatalf("ReviseBoss of an unknown boss = %v, want ErrBossMissing", err)
	}
	if _, err := schedule.ReviseBoss("b1", 0, 3, 60); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("ReviseBoss with zero capacity = %v, want ErrInvalidArgument", err)
	}
	if _, err := schedule.ReviseBoss("b1", 4, 3, 0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("ReviseBoss with zero reward = %v, want ErrInvalidArgument", err)
	}
	stored, ok := schedule.Boss("b1")
	if !ok || stored != wantRevised {
		t.Fatalf("Boss(b1) = %+v/%v, want the revised boss", stored, ok)
	}
	if got := schedule.BossCount(); got != 1 {
		t.Fatalf("BossCount() = %d, want 1", got)
	}
	stats := schedule.Stats()
	if stats.Registered != 1 || stats.Revised != 1 || stats.Rejected != 10 {
		t.Fatalf("Stats() = %+v, want one boss, one revision and ten rejections", stats)
	}
}

func TestSpawnCreatesOpenWindow(t *testing.T) {
	schedule := newWorldBossSchedule(t)
	registerBoss(t, schedule, impl.BossSpec{BossID: "b1", Capacity: 3, RespawnCycles: 2, RewardUnits: 50})
	report := spawnBoss(t, schedule, "b1", 10)
	if report.SpawnID == "" {
		t.Fatal("Spawn(b1, 10) reported an empty window identifier")
	}
	wantReport := impl.SpawnReport{
		SpawnID: report.SpawnID, BossID: "b1", Cycle: 10, Capacity: 3,
		Joined: 0, Status: impl.SpawnOpen, BossSpawns: 1, Generation: 1,
	}
	if report != wantReport {
		t.Fatalf("Spawn(b1, 10) = %+v, want %+v", report, wantReport)
	}
	stored, ok := schedule.SpawnRecord(report.SpawnID)
	if !ok {
		t.Fatal("SpawnRecord did not report the opened window")
	}
	wantStored := impl.Spawn{
		SpawnID: report.SpawnID, BossID: "b1", Cycle: 10, Capacity: 3,
		Joined: 0, Status: impl.SpawnOpen, Sequence: 2, Generation: 1,
	}
	if stored != wantStored {
		t.Fatalf("SpawnRecord = %+v, want %+v", stored, wantStored)
	}
	if _, err := schedule.Spawn("b1", 11); !errors.Is(err, impl.ErrSpawnCooldown) {
		t.Fatalf("Spawn during cooldown = %v, want ErrSpawnCooldown", err)
	}
	second := spawnBoss(t, schedule, "b1", 12)
	if second.BossSpawns != 2 || second.Cycle != 12 {
		t.Fatalf("Spawn(b1, 12) = %+v, want the second window", second)
	}
	secondRecord, ok := schedule.SpawnRecord(second.SpawnID)
	if !ok || secondRecord.Sequence != 3 {
		t.Fatalf("SpawnRecord(second) = %+v/%v, want sequence 3", secondRecord, ok)
	}
	if _, err := schedule.Spawn("b1", 12); !errors.Is(err, impl.ErrSpawnExists) {
		t.Fatalf("duplicate Spawn(b1, 12) = %v, want ErrSpawnExists", err)
	}
	if _, err := schedule.Spawn("ghost", 1); !errors.Is(err, impl.ErrBossMissing) {
		t.Fatalf("Spawn of an unknown boss = %v, want ErrBossMissing", err)
	}
	if _, err := schedule.Spawn("b1", 0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Spawn in cycle zero = %v, want ErrInvalidArgument", err)
	}
	if got := schedule.SpawnCount(); got != 2 {
		t.Fatalf("SpawnCount() = %d, want 2", got)
	}
	windows := schedule.BossSpawns("b1", 10)
	if len(windows) != 2 || windows[0].Cycle != 10 || windows[1].Cycle != 12 {
		t.Fatalf("BossSpawns(b1, 10) = %+v, want cycle 10 then 12", windows)
	}
	if got := schedule.BossSpawns("b1", 0); len(got) != 0 {
		t.Fatalf("BossSpawns(b1, 0) = %+v, want no window", got)
	}
	if got := schedule.Spawns(); len(got) != 2 {
		t.Fatalf("Spawns() = %+v, want two windows", got)
	}
	stats := schedule.Stats()
	if stats.Spawned != 2 || stats.Spawns != 2 || stats.Open != 2 || stats.Rejected != 4 {
		t.Fatalf("Stats() = %+v, want two open windows and four rejections", stats)
	}
	summary, ok := schedule.BossSummary("b1")
	if !ok {
		t.Fatal("BossSummary(b1) did not report the boss")
	}
	wantSummary := impl.BossSummary{BossID: "b1", Spawns: 2, Open: 2, Generation: 1}
	if summary != wantSummary {
		t.Fatalf("BossSummary(b1) = %+v, want %+v", summary, wantSummary)
	}
}

func TestJoinSpawnRegistersParticipants(t *testing.T) {
	schedule := newWorldBossSchedule(t)
	registerBoss(t, schedule, impl.BossSpec{BossID: "b1", Capacity: 3, RespawnCycles: 2, RewardUnits: 50})
	window := spawnBoss(t, schedule, "b1", 5)
	first := joinSpawn(t, schedule, window.SpawnID, "p1")
	wantFirst := impl.JoinReport{
		SpawnID: window.SpawnID, BossID: "b1", PlayerID: "p1", Joined: 1,
		Capacity: 3, Status: impl.SpawnOpen, PlayerJoins: 1, Generation: 1,
	}
	if first != wantFirst {
		t.Fatalf("Join(p1) = %+v, want %+v", first, wantFirst)
	}
	second := joinSpawn(t, schedule, window.SpawnID, "p2")
	if second.Joined != 2 || second.PlayerJoins != 1 {
		t.Fatalf("Join(p2) = %+v, want the second participant", second)
	}
	participant, ok := schedule.Participant(window.SpawnID, "p1")
	if !ok {
		t.Fatal("Participant(p1) did not report the join")
	}
	wantParticipant := impl.Participant{
		SpawnID: window.SpawnID, BossID: "b1", PlayerID: "p1", Sequence: 3, Generation: 1,
	}
	if participant != wantParticipant {
		t.Fatalf("Participant(p1) = %+v, want %+v", participant, wantParticipant)
	}
	if _, err := schedule.Join(window.SpawnID, "p1"); !errors.Is(err, impl.ErrParticipantExists) {
		t.Fatalf("duplicate Join(p1) = %v, want ErrParticipantExists", err)
	}
	if _, err := schedule.Join(window.SpawnID, ""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Join with an empty player = %v, want ErrInvalidArgument", err)
	}
	if _, err := schedule.Join("ghost", "p1"); !errors.Is(err, impl.ErrSpawnMissing) {
		t.Fatalf("Join of an unknown window = %v, want ErrSpawnMissing", err)
	}
	participants := schedule.SpawnParticipants(window.SpawnID)
	if len(participants) != 2 || participants[0].PlayerID != "p1" || participants[1].PlayerID != "p2" {
		t.Fatalf("SpawnParticipants = %+v, want p1 then p2", participants)
	}
	if got := schedule.ParticipationCount(window.SpawnID); got != 2 {
		t.Fatalf("ParticipationCount = %d, want 2", got)
	}
	if got := schedule.PlayerJoinCount("p1"); got != 1 {
		t.Fatalf("PlayerJoinCount(p1) = %d, want 1", got)
	}
	if got := schedule.PlayerJoinCount("p3"); got != 0 {
		t.Fatalf("PlayerJoinCount(p3) = %d, want 0", got)
	}
	joined := schedule.PlayerParticipations("p1")
	if len(joined) != 1 || joined[0] != wantParticipant {
		t.Fatalf("PlayerParticipations(p1) = %+v, want the stored join", joined)
	}
	stats := schedule.Stats()
	if stats.Participants != 2 || stats.Joins != 2 || stats.Rejected != 3 {
		t.Fatalf("Stats() = %+v, want two joins and three rejections", stats)
	}
	summary, ok := schedule.BossSummary("b1")
	if !ok || summary.Participants != 2 || summary.Open != 1 {
		t.Fatalf("BossSummary(b1) = %+v/%v, want two participants on one open window", summary, ok)
	}
}

func TestCloseSpawnStopsJoins(t *testing.T) {
	schedule := newWorldBossSchedule(t)
	registerBoss(t, schedule, impl.BossSpec{BossID: "b1", Capacity: 3, RespawnCycles: 2, RewardUnits: 50})
	window := spawnBoss(t, schedule, "b1", 1)
	joinSpawn(t, schedule, window.SpawnID, "p1")
	closed := closeSpawn(t, schedule, window.SpawnID)
	wantClosed := impl.Spawn{
		SpawnID: window.SpawnID, BossID: "b1", Cycle: 1, Capacity: 3,
		Joined: 1, Status: impl.SpawnClosed, Sequence: 4, Generation: 1,
	}
	if closed != wantClosed {
		t.Fatalf("CloseSpawn = %+v, want %+v", closed, wantClosed)
	}
	if _, err := schedule.Join(window.SpawnID, "p2"); !errors.Is(err, impl.ErrSpawnState) {
		t.Fatalf("Join a closed window = %v, want ErrSpawnState", err)
	}
	if _, err := schedule.CloseSpawn(window.SpawnID); !errors.Is(err, impl.ErrSpawnState) {
		t.Fatalf("repeated CloseSpawn = %v, want ErrSpawnState", err)
	}
	if _, err := schedule.CloseSpawn("ghost"); !errors.Is(err, impl.ErrSpawnMissing) {
		t.Fatalf("CloseSpawn of an unknown window = %v, want ErrSpawnMissing", err)
	}
	stats := schedule.Stats()
	if stats.Closures != 1 || stats.Open != 0 || stats.Closed != 1 || stats.Participants != 1 {
		t.Fatalf("Stats() = %+v, want one closed window with one participant", stats)
	}
	if stats.Rejected != 3 {
		t.Fatalf("Stats().Rejected = %d, want 3", stats.Rejected)
	}
	summary, ok := schedule.BossSummary("b1")
	if !ok {
		t.Fatal("BossSummary(b1) did not report the boss")
	}
	wantSummary := impl.BossSummary{BossID: "b1", Spawns: 1, Open: 0, Closed: 1, Participants: 1, Generation: 1}
	if summary != wantSummary {
		t.Fatalf("BossSummary(b1) = %+v, want %+v", summary, wantSummary)
	}
}

func TestSpawnRejectsInvalidWindow(t *testing.T) {
	schedule := newWorldBossSchedule(t)
	registerBoss(t, schedule, impl.BossSpec{BossID: "b1", Capacity: 2, RespawnCycles: 3, RewardUnits: 10})
	if _, err := schedule.Spawn("b1", 0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Spawn in cycle zero = %v, want ErrInvalidArgument", err)
	}
	if _, err := schedule.Spawn("ghost", 1); !errors.Is(err, impl.ErrBossMissing) {
		t.Fatalf("Spawn of an unknown boss = %v, want ErrBossMissing", err)
	}
	spawnBoss(t, schedule, "b1", 1)
	if _, err := schedule.Spawn("b1", 1); !errors.Is(err, impl.ErrSpawnExists) {
		t.Fatalf("duplicate Spawn(b1, 1) = %v, want ErrSpawnExists", err)
	}
	if _, err := schedule.Spawn("b1", 2); !errors.Is(err, impl.ErrSpawnCooldown) {
		t.Fatalf("Spawn(b1, 2) = %v, want ErrSpawnCooldown", err)
	}
	if _, err := schedule.Spawn("b1", 3); !errors.Is(err, impl.ErrSpawnCooldown) {
		t.Fatalf("Spawn(b1, 3) = %v, want ErrSpawnCooldown", err)
	}
	spawnBoss(t, schedule, "b1", 4)
	if _, err := schedule.Spawn("b1", 3); !errors.Is(err, impl.ErrSpawnCooldown) {
		t.Fatalf("Spawn behind the last window = %v, want ErrSpawnCooldown", err)
	}
	stats := schedule.Stats()
	if stats.Spawned != 2 || stats.Spawns != 2 || stats.Rejected != 6 {
		t.Fatalf("Stats() = %+v, want two windows and six rejections", stats)
	}
	windows := schedule.BossSpawns("b1", 5)
	if len(windows) != 2 || windows[0].Cycle != 1 || windows[1].Cycle != 4 {
		t.Fatalf("BossSpawns(b1, 5) = %+v, want cycle 1 then 4", windows)
	}
}

func TestJoinRejectsInvalidParticipant(t *testing.T) {
	schedule := newWorldBossSchedule(t)
	registerBoss(t, schedule, impl.BossSpec{BossID: "b1", Capacity: 2, RespawnCycles: 1, RewardUnits: 10})
	first := spawnBoss(t, schedule, "b1", 1)
	second := spawnBoss(t, schedule, "b1", 2)
	joinSpawn(t, schedule, first.SpawnID, "p1")
	if _, err := schedule.Join(first.SpawnID, "p1"); !errors.Is(err, impl.ErrParticipantExists) {
		t.Fatalf("duplicate Join(p1) = %v, want ErrParticipantExists", err)
	}
	if _, err := schedule.Join(first.SpawnID, ""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Join with an empty player = %v, want ErrInvalidArgument", err)
	}
	joinSpawn(t, schedule, first.SpawnID, "p2")
	if _, err := schedule.Join(first.SpawnID, "p3"); !errors.Is(err, impl.ErrSpawnFull) {
		t.Fatalf("Join a full window = %v, want ErrSpawnFull", err)
	}
	closeSpawn(t, schedule, second.SpawnID)
	if _, err := schedule.Join(second.SpawnID, "p1"); !errors.Is(err, impl.ErrSpawnState) {
		t.Fatalf("Join a closed window = %v, want ErrSpawnState", err)
	}
	if _, ok := schedule.Participant(first.SpawnID, "p3"); ok {
		t.Fatal("Participant(p3) reported a join that was never made")
	}
	if got := schedule.PlayerJoinCount("p1"); got != 1 {
		t.Fatalf("PlayerJoinCount(p1) = %d, want 1", got)
	}
	if got := schedule.PlayerJoinCount("p3"); got != 0 {
		t.Fatalf("PlayerJoinCount(p3) = %d, want 0", got)
	}
	stats := schedule.Stats()
	if stats.Participants != 2 || stats.Joins != 2 || stats.Rejected != 4 {
		t.Fatalf("Stats() = %+v, want two joins and four rejections", stats)
	}
	if got := schedule.ParticipationCount(first.SpawnID); got != 2 {
		t.Fatalf("ParticipationCount(first) = %d, want 2", got)
	}
	if got := schedule.ParticipationCount(second.SpawnID); got != 0 {
		t.Fatalf("ParticipationCount(second) = %d, want 0", got)
	}
}

func TestReviseBossKeepsExistingWindows(t *testing.T) {
	schedule := newWorldBossSchedule(t)
	registerBoss(t, schedule, impl.BossSpec{BossID: "b1", Capacity: 2, RespawnCycles: 1, RewardUnits: 10})
	first := spawnBoss(t, schedule, "b1", 1)
	revised, err := schedule.ReviseBoss("b1", 4, 2, 20)
	if err != nil {
		t.Fatalf("ReviseBoss(b1): %v", err)
	}
	wantRevised := impl.Boss{
		BossID: "b1", Capacity: 4, RespawnCycles: 2, RewardUnits: 20,
		Version: 2, Sequence: 3, Generation: 1,
	}
	if revised != wantRevised {
		t.Fatalf("ReviseBoss(b1) = %+v, want %+v", revised, wantRevised)
	}
	stored, ok := schedule.SpawnRecord(first.SpawnID)
	if !ok || stored.Capacity != 2 {
		t.Fatalf("SpawnRecord(first) = %+v/%v, want the original capacity", stored, ok)
	}
	if _, err := schedule.Spawn("b1", 2); !errors.Is(err, impl.ErrSpawnCooldown) {
		t.Fatalf("Spawn(b1, 2) = %v, want ErrSpawnCooldown", err)
	}
	second := spawnBoss(t, schedule, "b1", 3)
	if second.Capacity != 4 {
		t.Fatalf("Spawn(b1, 3) = %+v, want the revised capacity", second)
	}
	joinSpawn(t, schedule, first.SpawnID, "p1")
	joinSpawn(t, schedule, first.SpawnID, "p2")
	if _, err := schedule.Join(first.SpawnID, "p3"); !errors.Is(err, impl.ErrSpawnFull) {
		t.Fatalf("Join the old window past its capacity = %v, want ErrSpawnFull", err)
	}
	for _, playerID := range []string{"p1", "p2", "p3", "p4"} {
		joinSpawn(t, schedule, second.SpawnID, playerID)
	}
	if _, err := schedule.Join(second.SpawnID, "p5"); !errors.Is(err, impl.ErrSpawnFull) {
		t.Fatalf("Join the revised window past its capacity = %v, want ErrSpawnFull", err)
	}
	if got := schedule.PlayerJoinCount("p1"); got != 2 {
		t.Fatalf("PlayerJoinCount(p1) = %d, want 2", got)
	}
	summary, ok := schedule.BossSummary("b1")
	if !ok {
		t.Fatal("BossSummary(b1) did not report the boss")
	}
	wantSummary := impl.BossSummary{BossID: "b1", Spawns: 2, Open: 2, Participants: 6, Generation: 1}
	if summary != wantSummary {
		t.Fatalf("BossSummary(b1) = %+v, want %+v", summary, wantSummary)
	}
	stats := schedule.Stats()
	if stats.Revised != 1 || stats.Participants != 6 || stats.Joins != 6 || stats.Rejected != 3 {
		t.Fatalf("Stats() = %+v, want one revision, six joins and three rejections", stats)
	}
}

func TestBossIndexTracksSpawnsAndParticipation(t *testing.T) {
	cfg := testWorldBossConfig()
	cfg.MaxBosses = 4
	cfg.MaxSpawns = 10
	cfg.MaxParticipants = 10
	cfg.MaxCapacity = 4
	cfg.MaxSpawnsPerBoss = 3
	cfg.AuditBudget = 2
	schedule := impl.NewWorldBossSpawnSchedule(cfg)
	for _, bossID := range []string{"b1", "b2", "b3"} {
		registerBoss(t, schedule, impl.BossSpec{
			BossID: bossID, Capacity: 4, RespawnCycles: 1, RewardUnits: 10,
		})
	}
	first := spawnBoss(t, schedule, "b1", 1)
	second := spawnBoss(t, schedule, "b1", 2)
	third := spawnBoss(t, schedule, "b1", 3)
	if _, err := schedule.Spawn("b1", 4); !errors.Is(err, impl.ErrSpawnLimit) {
		t.Fatalf("fourth window for b1 = %v, want ErrSpawnLimit", err)
	}
	other := spawnBoss(t, schedule, "b2", 1)
	last := spawnBoss(t, schedule, "b3", 1)
	joinSpawn(t, schedule, first.SpawnID, "p1")
	joinSpawn(t, schedule, first.SpawnID, "p2")
	joinSpawn(t, schedule, second.SpawnID, "p1")
	joinSpawn(t, schedule, other.SpawnID, "p3")
	windows := schedule.BossSpawns("b1", 2)
	if len(windows) != 2 || windows[0].SpawnID != first.SpawnID || windows[1].SpawnID != second.SpawnID {
		t.Fatalf("BossSpawns(b1, 2) = %+v, want the first two windows", windows)
	}
	if got := schedule.BossSpawns("b1", 0); len(got) != 0 {
		t.Fatalf("BossSpawns(b1, 0) = %+v, want no window", got)
	}
	if got := schedule.BossSpawns("b9", 2); len(got) != 0 {
		t.Fatalf("BossSpawns(b9, 2) = %+v, want no window", got)
	}
	joined := schedule.PlayerParticipations("p1")
	if len(joined) != 2 || joined[0].SpawnID != first.SpawnID || joined[1].SpawnID != second.SpawnID {
		t.Fatalf("PlayerParticipations(p1) = %+v, want the first two windows", joined)
	}
	if got := schedule.PlayerJoinCount("p2"); got != 1 {
		t.Fatalf("PlayerJoinCount(p2) = %d, want 1", got)
	}
	if got := schedule.PlayerJoinCount("p3"); got != 1 {
		t.Fatalf("PlayerJoinCount(p3) = %d, want 1", got)
	}
	summary, ok := schedule.BossSummary("b1")
	if !ok {
		t.Fatal("BossSummary(b1) did not report the boss")
	}
	wantSummary := impl.BossSummary{BossID: "b1", Spawns: 3, Open: 3, Participants: 3, Generation: 1}
	if summary != wantSummary {
		t.Fatalf("BossSummary(b1) = %+v, want %+v", summary, wantSummary)
	}
	secondSummary, ok := schedule.BossSummary("b2")
	if !ok {
		t.Fatal("BossSummary(b2) did not report the boss")
	}
	wantSecond := impl.BossSummary{BossID: "b2", Spawns: 1, Open: 1, Participants: 1, Generation: 1}
	if secondSummary != wantSecond {
		t.Fatalf("BossSummary(b2) = %+v, want %+v", secondSummary, wantSecond)
	}
	if _, ok := schedule.BossSummary("b9"); ok {
		t.Fatal("BossSummary(b9) reported an undefined boss")
	}
	registerBoss(t, schedule, impl.BossSpec{BossID: "b4", Capacity: 1, RespawnCycles: 1, RewardUnits: 10})
	if _, err := schedule.RegisterBoss(impl.BossSpec{
		BossID: "b5", Capacity: 1, RespawnCycles: 1, RewardUnits: 10,
	}); !errors.Is(err, impl.ErrBossLimit) {
		t.Fatalf("RegisterBoss past the boss limit = %v, want ErrBossLimit", err)
	}
	spawnBoss(t, schedule, "b4", 1)
	stats := schedule.Stats()
	if stats.Bosses != 4 || stats.Spawns != 6 || stats.Participants != 4 || stats.Joins != 4 {
		t.Fatalf("Stats() = %+v, want four bosses, six windows and four joins", stats)
	}
	if stats.Open != 6 || stats.Rejected != 2 {
		t.Fatalf("Stats() = %+v, want six open windows and two rejections", stats)
	}
	if got := schedule.SpawnCount(); got != 6 {
		t.Fatalf("SpawnCount() = %d, want 6", got)
	}
	if got := schedule.ParticipationCount(last.SpawnID); got != 0 {
		t.Fatalf("ParticipationCount(b3 window) = %d, want 0", got)
	}
	if third.Joined != 0 {
		t.Fatalf("third b1 window joined = %d, want 0", third.Joined)
	}
}

func TestAuditStaysWithinBudget(t *testing.T) {
	cfg := testWorldBossConfig()
	cfg.MaxBosses = 100
	cfg.MaxSpawns = 100
	cfg.MaxParticipants = 100
	cfg.MaxCapacity = 2
	cfg.MaxSpawnsPerBoss = 2
	cfg.AuditBudget = 16
	schedule := impl.NewWorldBossSpawnSchedule(cfg)
	for i := 0; i < 40; i++ {
		bossID := fmt.Sprintf("boss-%02d", i)
		playerID := fmt.Sprintf("player-%02d", i)
		registerBoss(t, schedule, impl.BossSpec{
			BossID: bossID, Capacity: 2, RespawnCycles: 1, RewardUnits: 10,
		})
		window := spawnBoss(t, schedule, bossID, 1)
		joinSpawn(t, schedule, window.SpawnID, playerID)
	}
	if got := schedule.RotateGeneration(); got != 2 {
		t.Fatalf("RotateGeneration() = %d, want 2", got)
	}
	if got := schedule.Generation(); got != 2 {
		t.Fatalf("Generation() after rotation = %d, want 2", got)
	}
	examined := 0
	rounds := 0
	var last impl.AuditReport
	for examined < 40 && rounds < 8 {
		report, err := schedule.Audit()
		if err != nil {
			t.Fatalf("Audit round %d: %v", rounds, err)
		}
		if report.Examined < 0 || report.Examined > cfg.AuditBudget {
			t.Fatalf("Audit round %d examined %d entries, want at most %d", rounds, report.Examined, cfg.AuditBudget)
		}
		if report.Repaired != report.Examined || report.Retained != 0 {
			t.Fatalf("Audit round %d = %+v, want every stale entry rebuilt", rounds, report)
		}
		if report.BudgetLeft != cfg.AuditBudget-report.Examined {
			t.Fatalf("Audit round %d left %d entries of budget, want %d", rounds, report.BudgetLeft, cfg.AuditBudget-report.Examined)
		}
		if report.Generation != 2 {
			t.Fatalf("Audit round %d generation = %d, want 2", rounds, report.Generation)
		}
		examined += report.Examined
		rounds++
		last = report
	}
	if examined != 40 {
		t.Fatalf("audited %d entries over %d passes, want 40", examined, rounds)
	}
	if rounds < 3 {
		t.Fatalf("40 entries were audited in %d passes, want at least 3 bounded passes", rounds)
	}
	if got := schedule.LastAudit(); got != last {
		t.Fatalf("LastAudit() = %+v, want the latest pass %+v", got, last)
	}
	if got := schedule.Stats().Repaired; got != 40 {
		t.Fatalf("Stats().Repaired = %d, want 40", got)
	}
	summary, ok := schedule.BossSummary("boss-00")
	if !ok || summary.Spawns != 1 || summary.Participants != 1 {
		t.Fatalf("BossSummary(boss-00) = %+v/%v, want one window with one participant", summary, ok)
	}
	if got := schedule.SpawnCount(); got != 40 {
		t.Fatalf("SpawnCount() = %d, want 40", got)
	}
}

func TestSnapshotRestoresSchedule(t *testing.T) {
	schedule := newWorldBossSchedule(t)
	registerBoss(t, schedule, impl.BossSpec{BossID: "b1", Capacity: 3, RespawnCycles: 2, RewardUnits: 50})
	registerBoss(t, schedule, impl.BossSpec{BossID: "b2", Capacity: 2, RespawnCycles: 1, RewardUnits: 10})
	first := spawnBoss(t, schedule, "b1", 1)
	joinSpawn(t, schedule, first.SpawnID, "p1")
	joinSpawn(t, schedule, first.SpawnID, "p2")
	closeSpawn(t, schedule, first.SpawnID)
	second := spawnBoss(t, schedule, "b2", 1)
	joinSpawn(t, schedule, second.SpawnID, "p1")
	data, err := schedule.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewWorldBossSpawnSchedule(impl.WorldBossConfig{
		MaxBosses:        1,
		MaxSpawns:        1,
		MaxParticipants:  1,
		MaxCapacity:      1,
		MaxSpawnsPerBoss: 1,
		AuditBudget:      1,
	})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != testWorldBossConfig() {
		t.Fatalf("Config() after restore = %+v, want the checkpointed bounds", got)
	}
	if got := fresh.Generation(); got != 1 {
		t.Fatalf("Generation() after restore = %d, want 1", got)
	}
	if got := fresh.BossCount(); got != 2 {
		t.Fatalf("BossCount() after restore = %d, want 2", got)
	}
	if got := fresh.SpawnCount(); got != 2 {
		t.Fatalf("SpawnCount() after restore = %d, want 2", got)
	}
	boss, ok := fresh.Boss("b1")
	if !ok || boss.Capacity != 3 || boss.RespawnCycles != 2 || boss.RewardUnits != 50 {
		t.Fatalf("Boss(b1) after restore = %+v/%v, want the checkpointed boss", boss, ok)
	}
	summary, ok := fresh.BossSummary("b1")
	if !ok {
		t.Fatal("BossSummary(b1) after restore did not report the boss")
	}
	wantSummary := impl.BossSummary{BossID: "b1", Spawns: 1, Open: 0, Closed: 1, Participants: 2, Generation: 1}
	if summary != wantSummary {
		t.Fatalf("BossSummary(b1) after restore = %+v, want %+v", summary, wantSummary)
	}
	participant, ok := fresh.Participant(first.SpawnID, "p1")
	if !ok || participant.Sequence != 4 {
		t.Fatalf("Participant(b1, p1) after restore = %+v/%v, want sequence 4", participant, ok)
	}
	if got := fresh.PlayerJoinCount("p1"); got != 2 {
		t.Fatalf("PlayerJoinCount(p1) after restore = %d, want 2", got)
	}
	continued := spawnBoss(t, fresh, "b1", 3)
	if continued.Capacity != 3 || continued.BossSpawns != 2 {
		t.Fatalf("Spawn(b1, 3) after restore = %+v, want the next window", continued)
	}
	third, ok := fresh.SpawnRecord(continued.SpawnID)
	if !ok || third.Sequence != 9 {
		t.Fatalf("SpawnRecord after restore = %+v/%v, want sequence 9", third, ok)
	}
	joined := joinSpawn(t, fresh, continued.SpawnID, "p3")
	if joined.Joined != 1 || joined.PlayerJoins != 1 {
		t.Fatalf("Join(p3) after restore = %+v, want one participant", joined)
	}
	rejoined, ok := fresh.Participant(continued.SpawnID, "p3")
	if !ok || rejoined.Sequence != 10 {
		t.Fatalf("Participant(p3) after restore = %+v/%v, want sequence 10", rejoined, ok)
	}
	stats := fresh.Stats()
	if stats.Open != 2 || stats.Closed != 1 || stats.Participants != 4 || stats.Joins != 4 {
		t.Fatalf("Stats() after restore = %+v, want two open windows and four participants", stats)
	}
	updated, ok := fresh.BossSummary("b1")
	if !ok {
		t.Fatal("BossSummary(b1) after the new window did not report the boss")
	}
	wantUpdated := impl.BossSummary{BossID: "b1", Spawns: 2, Open: 1, Closed: 1, Participants: 3, Generation: 1}
	if updated != wantUpdated {
		t.Fatalf("BossSummary(b1) after the new window = %+v, want %+v", updated, wantUpdated)
	}
}

func TestRestoreRejectsUnreadablePayload(t *testing.T) {
	schedule := newWorldBossSchedule(t)
	registerBoss(t, schedule, impl.BossSpec{BossID: "b1", Capacity: 2, RespawnCycles: 1, RewardUnits: 10})
	spawnBoss(t, schedule, "b1", 1)
	data, err := schedule.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	payloads := [][]byte{
		nil,
		{},
		[]byte("not-a-snapshot"),
		data[:len(data)/2],
		append(append([]byte{}, data...), 0),
	}
	for i, payload := range payloads {
		if err := schedule.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d) = %v, want ErrBadSnapshot", i, err)
		}
		if got := schedule.BossCount(); got != 1 {
			t.Fatalf("BossCount() after payload %d = %d, want 1", i, got)
		}
		if got := schedule.SpawnCount(); got != 1 {
			t.Fatalf("SpawnCount() after payload %d = %d, want 1", i, got)
		}
		if got := schedule.Generation(); got != 1 {
			t.Fatalf("Generation() after payload %d = %d, want 1", i, got)
		}
	}
}

func TestParallelSpawnsForSeparateBosses(t *testing.T) {
	schedule := newWorldBossSchedule(t)
	const bosses = 6
	for i := 0; i < bosses; i++ {
		registerBoss(t, schedule, impl.BossSpec{
			BossID: fmt.Sprintf("boss-%d", i), Capacity: 2, RespawnCycles: 1, RewardUnits: 10,
		})
	}
	var wg sync.WaitGroup
	results := make(chan impl.SpawnReport, bosses)
	failures := make(chan error, bosses)
	for i := 0; i < bosses; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			report, err := schedule.Spawn(fmt.Sprintf("boss-%d", index), 1)
			if err != nil {
				failures <- err
				return
			}
			results <- report
		}(i)
	}
	wg.Wait()
	close(results)
	close(failures)
	for err := range failures {
		t.Fatalf("Spawn: %v", err)
	}
	seen := make(map[string]bool)
	for report := range results {
		if report.SpawnID == "" {
			t.Fatalf("parallel spawn = %+v, want a window identifier", report)
		}
		if report.Cycle != 1 || report.Status != impl.SpawnOpen || report.Joined != 0 {
			t.Fatalf("parallel spawn = %+v, want an open cycle 1 window", report)
		}
		if seen[report.SpawnID] {
			t.Fatalf("duplicate spawn window %s", report.SpawnID)
		}
		seen[report.SpawnID] = true
	}
	if len(seen) != bosses {
		t.Fatalf("collected %d windows, want %d", len(seen), bosses)
	}
	if got := schedule.SpawnCount(); got != bosses {
		t.Fatalf("SpawnCount() = %d, want %d", got, bosses)
	}
	if got := schedule.Stats().Spawned; got != bosses {
		t.Fatalf("Stats().Spawned = %d, want %d", got, bosses)
	}
	if got := schedule.Stats().Rejected; got != 0 {
		t.Fatalf("Stats().Rejected = %d, want 0", got)
	}
	for i := 0; i < bosses; i++ {
		windows := schedule.BossSpawns(fmt.Sprintf("boss-%d", i), 5)
		if len(windows) != 1 || windows[0].Cycle != 1 {
			t.Fatalf("BossSpawns(boss-%d) = %+v, want one cycle 1 window", i, windows)
		}
	}
}
