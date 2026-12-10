# batch67-go-game-world-boss-spawn-schedule

- 模块路径：`gsb/batch67-go-game-world-boss-spawn-schedule`
- 包名：`task`
- 实现文件：`world_boss_spawn_schedule.go`
- 核心类型：`WorldBossSpawnSchedule`
- 用例目录：`tests/`

## 机制

世界 BOSS 刷新排期把首领定义、刷新区间、参与记录与首领和玩家两级参与索引放在同一份首领表、同一份代际和同一份校验预算里。首领按标识登记容量、刷新冷却与奖励单位，修订只推进版本，不影响已经打开的区间。刷新区间按首领与轮次唯一：同一首领在同一轮次只能打开一个区间，新区间的轮次不得早于上次轮次加上刷新冷却，容量在打开时按首领当时的容量固化。区间打开后可以登记参与，参与者按区间去重，登记顺序与参与索引顺序一致，关闭后不再接受参与。

首领索引按首领保存区间顺序与打开、关闭、参与小计，玩家索引按玩家保存参与过的区间顺序；区间查询、首领区间查询与玩家参与查询都经由这两级索引定位，不逐条翻看整张区间表。代际推进后，已有首领索引条目标记为旧的构建代际，校验按预算逐轮翻看首领索引条目并重新对齐计数，每轮最多翻看上限内的条目，游标从哪里停下就从哪里继续。合法快照带版本、边界、代际、序号、首领、区间、参与记录与计数，恢复到新实例后首领、区间、参与、索引与计数都能继续推进。

## 两个目标

目标一：同一首领在同一轮次只能打开一个刷新区间，同一玩家在同一区间只能参与一次，同一首领只能登记一次；打开、修订、参与、关闭与校验之后区间状态、首领区间数、参与人数与玩家参与数必须对得上；空标识、非法容量、非法冷却、非法奖励、重复首领、重复区间、冷却未到、区间已满、区间已关闭、未知首领与未知区间必须被拒绝且不改变现有记录。

目标二：区间与参与记录达到五万时，单次打开、单次参与、单次区间查询、单次首领区间查询与单轮校验的 p99 不高于五毫秒，常驻内存不高于六十四兆，单次参与与首领区间查询的候选比较不超过八次；每轮校验最多翻看三十二个首领索引条目，区间再多也不得抬高单轮开销。两个目标互相制约，不得为达成一个牺牲另一个。

## 对外方法

构造函数返回可用对象。`Config`、`Generation`、`Boss`、`Bosses`、`BossCount`、`SpawnRecord`、`Spawns`、`SpawnCount`、`BossSpawns`、`Participant`、`SpawnParticipants`、`PlayerParticipations`、`PlayerJoinCount`、`ParticipationCount`、`BossSummary`、`LastAudit`、`Stats` 只读当前状态；`Configure`、`RotateGeneration`、`RegisterBoss`、`ReviseBoss`、`Spawn`、`CloseSpawn`、`Join`、`Audit`、`Snapshot`、`Restore` 在桩状态下返回未实现错误或零值。

## 运行方式

```bash
cd "/mnt/d/CC-领域专项/工作区/batch67-go-3p/batch67-go-game-world-boss-spawn-schedule"
export GOCACHE=/home/admin/.cache/go-build-2p
gofmt -w .
go build ./...
go vet ./...
go test ./... -count=1 -v
```

桩状态下 15 条用例全部失败（15 FAIL / 0 PASS / 0 SKIP），实现完成后应全部通过。
