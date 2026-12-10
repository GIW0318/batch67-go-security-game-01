# batch67-go-game-raid-loot-council

本包为 2 分题 A 包，按 15 条测试模板组织。

- 模块路径：`gsb/batch67-go-game-raid-loot-council`
- 包名：`task`
- 实现文件：`raid_loot_council.go`
- 核心类型：`RaidLootCouncil`
- 用例目录：`tests/`

## 机制

团队拾取分配与分配记录索引共用一个实例。团队副本登记名单并占用玩家人数容量；掉落登记在开放副本下并记录物品，登记时捕获当前周期并推进修订号；分配把掉落一次性交给名单内的玩家，追加一条不可改的分配记录、推进分配序号与修订号，并同时抬高按玩家、按物品、按副本的计数。关闭副本只阻止新掉落登记，已登记的掉落仍可分配。过期动作按预算把已关闭副本中早于给定周期且未分配的掉落置为过期，开放副本的掉落不受影响；清理动作移除已过期掉落到索引，保留已分配掉落与全部分配记录。掉落、分配、名额、序号、周期、代际与预算共用同一份状态，整个实例可整体保存与恢复，快照对调用方不透明。

## 可观测行为

- 同一件掉落同时分给了两个人，两人都拿到了装备。
- 同一名玩家被两个分配请求同时记账，背包里多出一件。
- 分配记录攒到几万条后，单次分配、按玩家查询和每轮过期回收都明显变慢，进程内存一路上涨。
- 已经关闭的团队副本里未分配的掉落一直留着，新的掉落反而登记不进去。
- 整理过分配记录之后，原本先拿装备的玩家顺序对不上。

## 两个目标

- 目标一：同一件掉落只能被分配一次，同一名玩家对同一件掉落只能拿到一次；重复分配、未登记掉落、名单外玩家、已过期掉落与超额分配必须被拒绝且不改变现有账目；分配、过期与整理之后，剩余掉落的先后顺序、按玩家与按物品的计数必须对得上。
- 目标二：五万条掉落记录并存时，单次分配与单轮过期回收的 p99 耗时不高于五毫秒、常驻内存不高于六十四兆、单轮回收比较的记录不超过三十二条；记录再多也不得抬高单次开销。

两个目标互相制约，不得为达成一个牺牲另一个。

## 对外方法

构造函数返回可用对象。`Config`、`Generation`、`Cycle`、`Stats`、`Raid`、`Raids`、`Roster`、`CouncilMembers`、`CouncilSize`、`IsCouncilMember`、`Drop`、`RaidDrops`、`Drops`、`AwardRecord`、`PlayerAwards`、`RaidAwards`、`ItemAwards`、`AwardCount`、`PlayerAwardTotal`、`ItemAwardTotal`、`RaidAwardTotal` 只读当前状态；`Configure`、`AdvanceCycle`、`CreateRaid`、`CloseRaid`、`AddCouncilMember`、`RemoveCouncilMember`、`RegisterDrop`、`Award`、`Reconcile`、`Compact`、`Snapshot`、`Restore` 在桩状态下返回未实现错误。

## 运行

```bash
cd "/mnt/d/CC-领域专项/工作区/batch67-go-3p/batch67-go-game-raid-loot-council"
export GOCACHE=/home/admin/.cache/go-build-2p
export GOFLAGS=-mod=mod
gofmt -w .
go build ./...
go vet ./...
go test ./... -count=1 -v
```

桩状态下 15 条用例全部失败（15 FAIL / 0 PASS / 0 SKIP），实现完成后应全部通过。
