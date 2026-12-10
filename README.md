# batch67-go-game-quest-daily-reset

- 模块路径：`gsb/batch67-go-game-quest-daily-reset`
- 包名：`task`
- 实现文件：`quest_daily_reset.go`
- 核心类型：`QuestDailyResetLedger`
- 用例目录：`tests/`

## 机制

每日任务重置账本把任务定义、逐玩家进度、跨天重置与进度索引放在同一份状态、同一份修订号和同一个代际里。任务定义登记目标步数与奖励；每位玩家按任务保存一条进度，状态依次经过进行中、可领取、已领取或已放弃。开始与推进推进全局修订号，进度到达目标转为可领取，领取只发放一次奖励，放弃释放进行中名额。跨天推进只改变当前天数，不改动任何条目；到期条目按天数和追加顺序进入待重置索引。单玩家重置把该玩家所有到期条目清回进行中、进度归零并记为当天，全局清理每次只处理预算内的到期条目，两者共用同一份待重置索引与代际。按任务查询玩家与按状态查询玩家共用同一张进度索引，条目状态迁移、放弃与压缩都会同时维护索引。压缩移除已放弃条目及其索引，保留进行中、可领取与已领取条目。整个实例可整体保存与恢复，快照对调用方不透明。

## 两个目标

目标一：同一位玩家在同一天只能被重置一次，同一份进度只能清零一次，同一任务只能领取一次奖励；重复重置与重复领取不得再次生效，未完成任务领取、未知任务与超出名额必须被拒绝且不改变现有进度；重置、放弃、压缩与查询之后，剩余任务的先后顺序、进度、天数与人数必须对得上。

目标二：五万条进度记录并存时，单次重置与单次索引查询的 p99 不高于五毫秒，常驻内存不高于六十四兆，单轮检查与整理比较的条目不超过三十二条；每轮清理最多处理配置给定的到期条目，记录继续增加也不得抬高单次开销。两个目标互相制约，不得为达成一个牺牲另一个。

## 对外方法

构造函数返回可用对象。`Config`、`Day`、`Generation`、`Stats`、`ResetPending`、`Definition`、`Definitions`、`Lookup`、`PlayerProgress`、`ActiveCount`、`PlayersByQuest`、`PlayersByState` 只读当前状态；`Configure`、`Define`、`Start`、`AddProgress`、`Claim`、`Abandon`、`AdvanceDay`、`ResetPlayer`、`ResetDue`、`Compact`、`Snapshot`、`Restore` 在桩状态下返回未实现错误。

## 运行方式

```bash
cd "/mnt/d/CC-领域专项/工作区/batch67-go-3p/batch67-go-game-quest-daily-reset"
export GOCACHE=/home/admin/.cache/go-build-2p
gofmt -w .
go build ./...
go vet ./...
go test ./... -count=1 -v
```

桩状态下 15 条用例全部失败（15 FAIL / 0 PASS / 0 SKIP），实现完成后应全部通过。
