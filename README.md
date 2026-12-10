# batch67-go-game-raid-lockout-ledger

- 模块路径：`gsb/batch67-go-game-raid-lockout-ledger`
- 包名：`task`
- 实现文件：`raid_lockout_ledger.go`
- 核心类型：`RaidLockoutLedger`
- 用例目录：`tests/`

## 机制

团本冷却账本把逐条冷却登记与团本名单索引放在同一份记录、同一份代际和同一组预算里。每一份冷却登记编号、玩家、团本、难度、名单归属、状态、登记顺序、登记轮次与到期轮次；同一名玩家在同一团本同一难度下只能持有一份有效冷却。冷却先以预留态存在，锁定后成为正式冷却，释放与到期都是终态。名单按团本与难度创建，座位数固定，加入名单会同时占一个座位并生成一份预留冷却；名单封存会把全部预留冷却一次性锁定，封存后不再接受加入或离开，关闭后的名单可以被整理。

到期回收按预算逐轮推进，每轮只翻看上限内的记录，并把到期的预留或锁定记录转成终态，同时收回对应的名单座位。整理只清理终态冷却与已关闭的名单，仍然有效的冷却、名单、座位数与登记顺序必须原样保留。配置变更会推进账本代际，合法快照恢复到新实例后，冷却、名单、座位、代际与计数都能继续推进。

## 两个目标

目标一：同一名玩家在同一团本同一难度下只能有一份有效冷却，同一份冷却只能被锁定一次；加入、离开、封存与整理之后，剩余报名的先后顺序、座位数和人数必须对得上；空标识、未知冷却、重复加入、名单满员、越界难度与回退轮次必须被拒绝且不改变现有账本。

目标二：冷却记录达到五万条时，单次登记、单次锁定与每轮回收的 p99 不高于五毫秒，常驻内存不高于六十四兆，单次查询的候选比较不超过八次；每轮回收最多翻看三十二条记录，记录继续增加也不得抬高单次开销。两个目标互相制约，不得为达成一个牺牲另一个。

## 对外方法

构造函数返回可用对象。`Config`、`Cycle`、`Generation`、`Lookup`、`PlayerLockout`、`Lockouts`、`Roster`、`Rosters`、`Pending`、`Stats` 只读当前状态；`Configure`、`AdvanceTo`、`Reserve`、`Commit`、`Release`、`Extend`、`Reclaim`、`Compact`、`CreateRoster`、`JoinRoster`、`LeaveRoster`、`SealRoster`、`CloseRoster`、`Snapshot`、`Restore` 在桩状态下返回未实现错误。

## 运行方式

```bash
cd "/mnt/d/CC-领域专项/工作区/batch67-go-3p/batch67-go-game-raid-lockout-ledger"
export GOCACHE=/home/admin/.cache/go-build-2p
gofmt -w .
go build ./...
go vet ./...
go test ./... -count=1 -v
```

桩状态下 15 条用例全部失败（15 FAIL / 0 PASS / 0 SKIP），实现完成后应全部通过。
