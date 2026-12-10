# batch67-go-game-quest-reward-claim-ledger

本包为 2 分题 A 包，按 15 条测试模板组织。

- 模块路径：`gsb/batch67-go-game-quest-reward-claim-ledger`
- 包名：`task`
- 实现文件：`quest_reward_claim_ledger.go`
- 核心类型：`QuestRewardClaimLedger`
- 用例目录：`tests/`

## 机制

任务奖励领取与奖励档索引共用一个实例。奖励档登记基础奖励、加成比例与领取名额；任务定义挂在奖励档下并声明完成目标。每位玩家按任务保存一条完成记录，完成步数封顶在目标值，每次被接受的完成都推进修订号。领取把完成记录置为已领取、消耗奖励档的一个名额、追加一条不可改的领取记录并推进领取序号；重复领取、未完成、已过期、未知任务与名额耗尽都会被拒绝。批量结算按奖励档从最旧的完成记录开始付款，单轮只看配置上限内的记录，并受该档剩余名额约束。过期动作按预算把早于给定周期的未领取完成记录置为过期；清理动作移除已过期记录并回收空的玩家账，已领取记录与领取记录保持不变。完成、领取、奖励档名额、批量结算、过期与清理共用同一份修订号、序号、代际与预算，整个实例可整体保存与恢复，快照对调用方不透明。

## 可观测行为

- 玩家交完任务后奖励被发了两次，货币总额对不上。
- 同一名玩家同时提交同一个任务，两次都提示领取成功。
- 奖励档的名额在并发领取之后对不上，账上多出一笔。
- 领取记录攒到几万条后，单次领取和每日结算都明显变慢，进程内存一路上涨。
- 已经过期的完成记录一直留在账里，新的奖励反而领不出来。

## 两个目标

- 目标一：同一名玩家对同一个任务只能领取一次奖励，同一份完成记录只能被结算一次；重复领取、未完成、已过期、未知任务与超额领取必须被拒绝且不改变现有账目；领取、批量结算、过期与清理之后，剩余奖励档的名额、已付金额与记录顺序必须对得上。
- 目标二：五万条完成记录并存时，单次领取与单轮批量结算的 p99 耗时不高于五毫秒、常驻内存不高于六十四兆、单轮结算与过期检查比较的记录不超过三十二条；记录再多也不得抬高单次开销。

两个目标互相制约，不得为达成一个牺牲另一个。

## 对外方法

构造函数返回可用对象。`Config`、`Generation`、`Cycle`、`Stats`、`PendingClaims`、`Tier`、`Tiers`、`Quest`、`Quests`、`QuestsInTier`、`Completion`、`PlayerCompletions`、`LookupClaim`、`PlayerClaims`、`ClaimsInTier`、`TierPaid`、`TierRemaining` 只读当前状态；`Configure`、`AdvanceCycle`、`DefineTier`、`DefineQuest`、`RecordCompletion`、`Claim`、`SettleTier`、`Reconcile`、`Compact`、`Snapshot`、`Restore` 在桩状态下返回未实现错误。

## 运行

```bash
cd "/mnt/d/CC-领域专项/工作区/batch67-go-3p/batch67-go-game-quest-reward-claim-ledger"
export GOCACHE=/home/admin/.cache/go-build-2p
export GOFLAGS=-mod=mod
gofmt -w .
go build ./...
go vet ./...
go test ./... -count=1 -v
```

桩状态下 15 条用例全部失败（15 FAIL / 0 PASS / 0 SKIP），实现完成后应全部通过。
